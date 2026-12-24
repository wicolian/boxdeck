import * as T from './vendor/three.js';
import { common, ICE, DEEP } from './mind-cortex.js';
import { seed } from './mind-shapes.js';
export function dotLayer(points, U) {
  const {
    positions: [dp],
    normals: dn,
    style: ds,
  } = points;
  const gd = new T.BufferGeometry();
  gd.setAttribute('position', new T.BufferAttribute(dp, 3));
  gd.setAttribute('normal', new T.BufferAttribute(dn, 3));
  gd.setAttribute('seed', new T.BufferAttribute(ds, 4));
  const dots = new T.Points(
    gd,
    new T.ShaderMaterial({
      uniforms: U,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: false,
      vertexShader: `attribute vec3 galaxy,helix,disc; attribute vec4 seed;attribute float settled; uniform vec4 weights;uniform float used, machineMix;uniform float clock,px,focus;varying vec3 vCol;${common}
  void main(){vec3 p=(position+normal*(.002+.012*seed.y))*weights.x+galaxy*weights.y+helix*weights.z+disc*weights.w;vec4 m=modelViewMatrix*vec4(p,1.);vec3 N=normalize(normalMatrix*normal);float f=dot(N,normalize(-m.xyz));
   float s=seed.w;vec3 tint=mix(${ICE},${DEEP},s);
   float face=smoothstep(-.25,.10,f);float tw=.72+.28*sin(clock*(.6+1.7*seed.x)+seed.x*90.);
   float big=seed.y;float sz=(.80+.62*seed.x+3.4*big)*(7./-m.z);
   float blur=abs(-m.z-focus);float cz=clamp((blur-1.0)*2.2,0.,14.);float area=sz*sz/((sz+cz)*(sz+cz));
   gl_PointSize=(sz+cz)*px*2.02;
   vec3 kL=normalize(vec3(-.55,.75,.45));float kk=pow(clamp(dot(N,kL)*.6+.4,0.,1.),2.);float e=(.10+.95*pow(min(seed.z,1.5),2.6)+1.5*big)*tw*mix(.05,1.,face)*area*(.30+1.1*kk+.8*pow(1.-abs(f),3.));
   vCol=mix(tint,vec3(.86,.95,1.),.12+.5*big+.22*smoothstep(.7,1.5,seed.z))*e*1.45;
  vec3 other=mix(tint,mix(tint*.045,vec3(.65,.86,1.),step(seed.x,used)),weights.w);
  vCol=mix(other*(.6+seed.z),vCol,weights.x);
  vCol+=vec3(.66,.86,1.)*max(0.,1.-abs(clock-settled)*.65)*6.;
  vCol*=1.-machineMix;
  gl_Position=projectionMatrix*m;
  gl_Position.xy*=1.-machineMix;}`,
      fragmentShader: `varying vec3 vCol;void main(){float d=length(gl_PointCoord-.5)*2.;float a=exp(-d*d*4.6)-.01;if(a<=0.)discard;gl_FragColor=vec4(vCol*a,1.);}`,
    }),
  );
  dots.renderOrder = 5;
  for (const [i, name] of ['galaxy', 'helix', 'disc'].entries())
    gd.setAttribute(name, new T.BufferAttribute(points.positions[i + 1], 3));
  gd.setAttribute('settled', new T.BufferAttribute(points.settled, 1));
  dots.frustumCulled = false;
  const { lp, ln, le } = points;

  const gl = new T.BufferGeometry();
  gl.setAttribute('position', new T.BufferAttribute(lp, 3));
  gl.setAttribute('normal', new T.BufferAttribute(ln, 3));
  gl.setAttribute('end', new T.BufferAttribute(le, 1));
  const fur = new T.LineSegments(
    gl,
    new T.ShaderMaterial({
      uniforms: U,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: true,
      vertexShader: `uniform float shellAlpha;attribute float end;varying vec3 vCol;${common}void main(){vec4 m=modelViewMatrix*vec4(position,1.);vec3 N=normalize(normalMatrix*normal);float f=abs(dot(N,normalize(-m.xyz)));float cb=step(5.,end);float t=end-10.*cb;vec3 tint=mix(${ICE},${DEEP},max(side(position),cb));vCol=tint*pow(1.-f,3.)*.55*(1.-t)*shellAlpha;gl_Position=projectionMatrix*m;}`,
      fragmentShader: `varying vec3 vCol;void main(){gl_FragColor=vec4(vCol,1.);}`,
    }),
  );
  fur.renderOrder = 4;
  return { dots, fur };
}
export function signals(points, live, U, low) {
  const group = new T.Group();
  const rnd = seed('connections');
  const focus = new Map();
  const core = new T.Vector3(0.05, -0.12, 0.12);
  const { index, positions } = points;
  const pos = (id) => new T.Vector3().fromArray(positions[0], index.get(id) * 3);
  const need = new Set(live.needsYou?.map((a) => a.threadId));
  const all = [],
    kinds = [],
    F = [];
  for (const [id, i] of index) {
    if (F.length >= (low ? 240 : 620)) break;
    if (points.style[4 * i + 2] > 0.3) F.push([pos(id), 0, core]);
  }
  const work = [];
  const waiting = [];
  for (const a of live.agents || []) {
    const id = a.threadId;
    if (!index.has(id)) continue;
    const p = pos(id),
      ask = need.has(id);
    const src = index.has(a.parentId) ? pos(a.parentId) : core;
    F.push([p, ask ? 2 : 1, src]);
    all.push(p);
    focus.set(id, p);
    kinds.push(ask ? -1 : work.length);
    (ask ? waiting : work).push(p);
  }
  const routes = [];
  const SEG = low ? 20 : 40,
    fp = [],
    fa = [];
  for (const [e, kind, start] of F) {
    const m = e
      .clone()
      .lerp(start, 0.42)
      .add(new T.Vector3((rnd() - 0.5) * 0.75, (rnd() - 0.5) * 0.75 + 0.12, (rnd() - 0.5) * 0.75));
    const curve = new T.QuadraticBezierCurve3(start, m, e);
    if (kind === 1) routes.push(curve);
    const cv = curve.getPoints(SEG),
      s = rnd();
    for (let i = 0; i < SEG; i++)
      for (const j of [i, i + 1]) {
        fp.push(cv[j].x, cv[j].y, cv[j].z);
        fa.push(j / SEG, s, kind);
      }
  }
  const gf = new T.BufferGeometry();
  gf.setAttribute('position', new T.BufferAttribute(new Float32Array(fp), 3));
  gf.setAttribute('along', new T.BufferAttribute(new Float32Array(fa), 3));
  const wires = new T.LineSegments(
    gf,
    new T.ShaderMaterial({
      uniforms: U,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: false,
      vertexShader: `attribute vec3 along;varying vec3 vA;varying vec3 vP;void main(){vA=along;vP=position;gl_Position=projectionMatrix*modelViewMatrix*vec4(position,1.);}`,
      fragmentShader: `varying vec3 vA,vP;uniform float clock;${common}void main(){float s=side(vP);vec3 t=mix(${ICE},${DEEP},s);float live=step(.5,vA.z)*step(vA.z,1.5);float x=fract(vA.x-clock*(live>.5?.42:.10)-vA.y);float pulse=pow(x,live>.5?14.:26.);vec3 c=t*(.011+.13*pulse*(1.-live)+live*(.05+.10*pulse));c*=smoothstep(.02,.45,vA.x);gl_FragColor=vec4(c,1.);}`,
    }),
  );
  wires.renderOrder = 2;
  group.add(wires);
  // ---- the lights that matter: working agents, and the one that needs you
  const gs = new T.BufferGeometry();
  gs.setAttribute(
    'position',
    new T.BufferAttribute(new Float32Array(all.flatMap((v) => [v.x, v.y, v.z])), 3),
  );
  gs.setAttribute('kind', new T.BufferAttribute(new Float32Array(kinds), 1));
  const stars = new T.Points(
    gs,
    new T.ShaderMaterial({
      uniforms: { ...U, show: { value: 1 } },
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: false,
      vertexShader: `attribute float kind;uniform float clock,px;varying vec3 vC;varying float vK;void main(){vec4 m=modelViewMatrix*vec4(position*1.012,1.);vK=kind;float b=kind<0.?.86+.14*sin(clock*2.1):.82+.18*sin(clock*1.3+kind*2.);vC=(kind<0.?vec3(1.,.40,.06)*1.9:vec3(.80,.93,1.)*2.4)*b;gl_PointSize=(kind<0.?120.:150.)*px*7./-m.z;gl_Position=projectionMatrix*m;}`,
      fragmentShader: `varying vec3 vC;varying float vK;uniform float show;void main(){vec2 p=(gl_PointCoord-.5)*2.;float d=length(p);float a=2.6*exp(-d*d*520.)+.30*exp(-d*9.)+.05*exp(-abs(p.y)*70.)*exp(-abs(p.x)*5.);gl_FragColor=vec4(vC*max(a,0.)*show*(1.-smoothstep(.6,1.,d)),1.);}`,
    }),
  );
  stars.renderOrder = 6;
  group.add(stars);
  // ---- thoughts on the move: small comets that run from the middle out to each working agent
  const CT = 40,
    CN = routes.length * 2 * CT,
    cp = new Float32Array(CN * 3),
    cw = new Float32Array(CN);
  const gc = new T.BufferGeometry();
  gc.setAttribute('position', new T.BufferAttribute(cp, 3));
  gc.setAttribute('w', new T.BufferAttribute(cw, 1));
  const comets = new T.Points(
    gc,
    new T.ShaderMaterial({
      uniforms: U,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: false,
      vertexShader: `attribute float w;uniform float px;varying float vW;void main(){vec4 m=modelViewMatrix*vec4(position,1.);vW=w;gl_PointSize=(1.6+4.2*w)*px*7./-m.z;gl_Position=projectionMatrix*m;}`,
      fragmentShader: `varying float vW;void main(){float d=length(gl_PointCoord-.5)*2.;gl_FragColor=vec4(vec3(.62,.86,1.)*vW*vW*vW*.95*exp(-d*d*4.),1.);}`,
    }),
  );
  comets.frustumCulled = false;
  comets.renderOrder = 6;
  group.add(comets);
  const fly = (t) => {
    let q = 0;
    const v = new T.Vector3();
    routes.forEach((c, r) => {
      for (let j = 0; j < 2; j++) {
        const h = (t * 0.26 + j / 2 + r * 0.173) % 1;
        for (let i = 0; i < CT; i++) {
          const x = h * 1.15 - i * 0.0062;
          const on = x > 0 && x < 1;
          c.getPoint(on ? x : 0, v);
          v.toArray(cp, q * 3);
          cw[q++] = on ? (1 - i / CT) * Math.min(1, x * 6) : 0;
        }
      }
    });
    gc.attributes.position.needsUpdate = gc.attributes.w.needsUpdate = true;
  };

  return {
    group,
    focus,
    animate(t) {
      fly(t);
      U.hot.value.forEach((v, i) => {
        const w = work[i];
        if (w) v.set(w.x, w.y, w.z, 0.85 + 0.25 * Math.sin(t * 1.3 + i * 2));
        else v.w = 0;
      });
      const ask = waiting[0];
      if (ask) U.amber.value.set(ask.x, ask.y, ask.z, 0.9 + 0.2 * Math.sin(t * 2.1));
      else U.amber.value.w = 0;
    },
  };
}
