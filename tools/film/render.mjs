// node tools/film/render.mjs path/to/display-map.json path/to/film-directory
// The browser supplies the actual product renderer. One frame in flight,
// one encoder, no frame files. Publish only after all four encodes succeed.
import { createServer } from 'node:http';
import { readFile, writeFile, stat, rename, mkdir, mkdtemp, rm, copyFile } from 'node:fs/promises';
import { spawn, execFileSync } from 'node:child_process';
import { once } from 'node:events';
import { join } from 'node:path';
import { createHash, randomBytes } from 'node:crypto';

const [, , input, root] = process.argv;
if (!root) throw Error('Pass a display map file and a film directory');
import { readThreads, geometry } from './points.mjs';

const fps = 60,
  seconds = Number(process.env.LOOP_SECONDS || 6);
if (!Number.isInteger(seconds) || seconds < 2 || seconds > 20)
  throw Error('Loop length must be 2 to 20 seconds');
const counts = { in: 114, back: 114, agents: fps * seconds, home: fps * seconds };
const sha = (bytes) => createHash('sha256').update(bytes).digest('hex');
const assets = [
  'mind-cortex.js',
  'mind-fibres.js',
  'mind-shapes.js',
  'mind-scene.js',
  'mind-light.js',
  'mind-machines.js',
  'mind-machine-data.js',
  'vendor/three.js',
  'vendor/brain.bin',
];
const files = new Map([['frames.js', new URL('./frames.js', import.meta.url)]]);
for (const name of assets) files.set('mind/' + name, new URL('../../mind/' + name, import.meta.url));

await mkdir(root, { recursive: true, mode: 0o700 });
const current = join(root, 'film.json');
const last = await stat(current).catch((e) => {
  if (e.code !== 'ENOENT') throw e;
});
if (last && Date.now() - last.mtimeMs < 86400000) {
  console.log('Current film is less than a day old.');
  process.exit(0);
}
const threads = await readThreads(input);
const codes = await Promise.all([...files.values()].map(async (url) => sha(await readFile(url))));
const total = threads.reduce((n, t) => n + 1 + t.runs, 0);
const claude = threads.reduce(
  (n, t) => n + (/claude|sonnet|opus|haiku/i.test(t.account) ? 1 + t.runs : 0),
  0,
);
const stamp = join(root, '.input');
const previous = await readFile(stamp, 'utf8')
  .then(JSON.parse)
  .catch(() => null);
const inputState = {
  code: sha(JSON.stringify([codes, counts])),
  total,
  share: claude / Math.max(total, 1),
  projects: new Set(threads.map((t) => t.projectId)).size,
};
if (
  last &&
  previous?.code === inputState.code &&
  Math.abs(total - previous.total) < Math.max(1, 0.05 * previous.total) &&
  Math.abs(inputState.share - previous.share) < 0.03 &&
  Math.abs(inputState.projects - previous.projects) < Math.max(1, previous.projects * 0.1)
) {
  console.log('No material change in work, provider balance or grouping.');
  process.exit(0);
}
const fingerprint = JSON.stringify(inputState);
let codec;

function validateClip(file, frames) {
  const metadata = JSON.parse(
    execFileSync('ffprobe', [
      '-v',
      'error',
      '-show_streams',
      '-show_data_hash',
      'sha256',
      '-of',
      'json',
      file,
    ]),
  );
  const [video] = metadata.streams;
  if (
    metadata.streams.length !== 1 ||
    video?.codec_name !== 'h264' ||
    video.width !== 1920 ||
    video.height !== 1080 ||
    video.pix_fmt !== 'yuv420p' ||
    video.r_frame_rate !== '60/1' ||
    video.avg_frame_rate !== '60/1' ||
    Number(video.nb_frames) !== frames ||
    !video.extradata_hash ||
    (codec && codec !== video.extradata_hash)
  )
    throw Error('Incompatible video stream');
  codec = video.extradata_hash;
  const first = execFileSync(
    'ffprobe',
    ['-v', 'error', '-read_intervals', '%+#1', '-show_entries', 'packet=flags', '-of', 'csv=p=0', file],
    { encoding: 'utf8' },
  );
  if (!first.toString().startsWith('K')) throw Error('Missing initial keyframe');
  execFileSync('ffmpeg', [
    '-nostdin',
    '-v',
    'error',
    '-xerror',
    '-threads',
    '2',
    '-i',
    file,
    '-f',
    'null',
    '-',
  ]);
}

function validateJoins(clips) {
  for (const [name, from, to] of [
    ['in', 'home', 'agents'],
    ['back', 'agents', 'home'],
  ]) {
    for (const [i, loop] of [
      [0, from],
      [-1, to],
    ]) {
      if (JSON.stringify(clips[name].places.at(i)) !== JSON.stringify(clips[loop].places[0]))
        throw Error('Anchor discontinuity');
    }
  }
}

const clouds = await geometry(threads);
const temp = await mkdtemp(join(root, '.staging-'));
const clips = {};
let index = 0,
  nextFrame = 0,
  encoder,
  finished,
  lastPlaces,
  size = 0;
const base = '/' + randomBytes(24).toString('hex') + '/';
const server = createServer(async (req, res) => {
  const end = (code, data = '', type = 'text/plain') => {
    res.writeHead(code, {
      'Content-Type': type,
      'Cache-Control': 'no-store',
      'X-Content-Type-Options': 'nosniff',
    });
    res.end(data);
  };
  if (!req.url.startsWith(base)) return end(404);
  const path = req.url.slice(base.length);
  try {
    if (req.method === 'GET') {
      if (!path)
        return end(
          200,
          '<!doctype html><style>*{margin:0}canvas{width:1920px;height:1080px;display:block}</style><canvas></canvas><script type="module" src="frames.js"></script>',
          'text/html',
        );
      if (path === 'points/0' || path === 'points/1')
        return end(200, clouds[Number(path.at(-1))], 'application/octet-stream');
      if (path === 'map') return end(200, JSON.stringify({ counts }), 'application/json');
      if (files.has(path))
        return end(
          200,
          await readFile(files.get(path)),
          path.endsWith('.bin') ? 'application/octet-stream' : 'text/javascript',
        );
      return end(404);
    }
    const key = Object.keys(counts)[index];
    if (
      req.method !== 'POST' ||
      !key ||
      path !== key + '/' + nextFrame ||
      req.headers['content-type'] !== 'image/jpeg'
    )
      return end(403);
    const positions = JSON.parse(req.headers['x-places']);
    if (
      !Array.isArray(positions) ||
      positions.length !== 32 ||
      positions.some((p) => p.length !== 3 || !p.every(Number.isFinite) || p[2] < 0 || p[2] > 1)
    )
      throw Error('Invalid places');
    const output = join(temp, key + '.mp4');
    if (!nextFrame) {
      clips[key] = { frames: counts[key], places: [] };
      encoder = spawn(
        'ffmpeg',
        [
          '-nostdin',
          '-loglevel',
          'error',
          '-threads',
          '1',
          '-framerate',
          '60',
          '-f',
          'image2pipe',
          '-vcodec',
          'mjpeg',
          '-i',
          '-',
          '-an',
          '-c:v',
          'libx264',
          '-threads',
          '3',
          '-preset',
          'veryfast',
          '-crf',
          '17',
          '-maxrate',
          '18M',
          '-bufsize',
          '24M',
          '-pix_fmt',
          'yuv420p',
          '-g',
          '120',
          '-bf',
          '0',
          '-movflags',
          '+faststart',
          output,
        ],
        { stdio: ['pipe', 'ignore', 'inherit'] },
      );
      finished = once(encoder, 'close');
      encoder.stdin.on('error', (e) => console.error(e.message));
    }
    if (key === 'in' || key === 'back' || nextFrame === 0) clips[key].places.push(positions);
    else if (lastPlaces !== req.headers['x-places']) throw Error('Loop camera moved');
    lastPlaces = req.headers['x-places'];
    let bytes = 0;
    for await (const chunk of req) {
      bytes += chunk.length;
      if (bytes > 6 * 1024 * 1024 || encoder.stdin.destroyed)
        throw Error('Encoder unavailable or invalid image');
      if (!encoder.stdin.write(chunk)) await once(encoder.stdin, 'drain');
    }
    if (!bytes) throw Error('Empty image');
    if (++nextFrame === counts[key]) {
      encoder.stdin.end();
      const [exit] = await finished;
      if (exit !== 0) throw Error('Encoding failed');
      validateClip(output, counts[key]);
      const buf = await readFile(output);
      size += buf.length;
      if (buf.length > 96 * 1024 ** 2 || size > 256 * 1024 ** 2)
        throw Error('Film exceeds the delivery limit');
      Object.assign(clips[key], { bytes: buf.length, sha256: sha(buf) });
      console.log(key, counts[key], buf.length);
      nextFrame = 0;
      if (++index === 4) {
        validateJoins(clips);
        const version = sha(JSON.stringify(clips)).slice(0, 24);
        const manifest = JSON.stringify({ schema: 1, version, width: 1920, height: 1080, fps, clips });
        if (Buffer.byteLength(manifest) > 4 * 1024 ** 2) throw Error('Manifest too large');
        for (const name of ['brain-CREDITS.txt', 'brain-LICENSE.txt'])
          await copyFile(new URL('../../mind/vendor/' + name, import.meta.url), join(temp, name));
        await writeFile(join(temp, 'film.json'), manifest);
        await rename(temp, join(root, version));
        await writeFile(current + '.new', manifest);
        await rename(current + '.new', current);
        await writeFile(stamp, fingerprint);
        console.log('Published', version);
        end(200);
        server.close();
        return;
      }
    }
    end(200);
  } catch (error) {
    encoder?.kill();
    end(500);
    server.close();
    console.error(error.message);
    process.exitCode = 1;
    await rm(temp, { recursive: true, force: true });
  }
});
server.listen(0, '127.0.0.1', () => console.log('http://127.0.0.1:' + server.address().port + base));
