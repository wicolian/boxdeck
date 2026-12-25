# Shared display films

Run the renderer on the machine that holds the display data. It uses Node
22.13 or later, ffmpeg with libx264, ffprobe and a WebGL 2 browser. The
input can be the local T3 SQLite database or an anonymous JSON export from
the paired display map. Keep the output private, outside the source tree.

```sh
node tools/film/render.mjs "$INPUT" "$FILM_DIR"
```

Open the single-use loopback URL printed by this command in a fresh
1920×1080 browser at device scale 1. For a separate GPU host, forward
that one loopback port over SSH and open the same URL there. Keep the
URL private. Close the browser when its title becomes Complete or Failed.
The job does not install a schedule. Serialize invocations per output directory.

The database is opened read-only with short paged queries. Sampling runs
locally. The GPU receives the static renderer and mesh, frame counts and
two float buffers of XYZ point positions, one per colour. It reconstructs
normals from the public cortex. The worker receives no live agent state,
account names, timestamps, projects, thread identifiers or chat text.
The worker sends back frames plus projected positions. No sound, app
artwork, text or active agent lights are included.

The two loops default to six seconds. Set LOOP_SECONDS to a whole number
from 2 through 20 to change it. Flights last 114 frames at 60 fps.
The renderer decodes each finished clip, checks the stream settings and
frame counts, compares the first and last anchor positions with the loops,
and publishes the manifest after the versioned files. A failed run leaves
the previous manifest in place. The renderer skips work for 24 hours after
publication. After that it skips unchanged scenes until the total number of
chats and runs changes by 5%, the provider split by 3 percentage points, the
project count by 10%, or the rendering code or timing changes.

Set BOXDECK_TV_FILMS to the output directory on the server. The client
validates the downloaded sizes and SHA-256 before promotion. Preserve
the previous set while a display still uses it. The videos adapt the
[credited brain surface](../../mind/vendor/brain-CREDITS.txt) under
[CC BY-SA 3.0](../../mind/vendor/brain-LICENSE.txt). Keep the notices
with redistributed clips.
