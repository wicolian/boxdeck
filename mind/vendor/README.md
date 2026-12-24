The scene imports a local ES module from Three.js 0.188.0 (MIT). No network or build step is needed to run it. To reproduce the checked-in subset, unpack the npm tarball for three@0.188.0 and create an exports.js beside the package directory containing

```js
export { WebGLRenderer, Scene, OrthographicCamera, Points, ShaderMaterial, BufferGeometry, BufferAttribute, Vector3, Vector4, LineSegments, QuadraticBezierCurve3, MeshBasicMaterial, LessEqualDepth, BackSide, FrontSide, AdditiveBlending, Mesh, WebGLRenderTarget, HalfFloatType, UnsignedByteType, DoubleSide, Vector2, PerspectiveCamera, NoBlending, Float32BufferAttribute, Group } from './package/build/three.module.js'
```

Run `npx esbuild@0.28.2 exports.js --bundle --minify --format=esm --outfile=three.js`. Expand leading tabs to two-column stops and trim trailing whitespace in the generated shader text. Keep the package LICENSE as three-LICENSE.txt.

Geist is the Latin variable normal face from @fontsource-variable/geist 5.3.1 (files/geist-latin-wght-normal.woff2), with its SIL Open Font License in geist-LICENSE.txt.
