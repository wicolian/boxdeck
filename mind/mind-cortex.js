import * as T from './vendor/three.js';
export const ICE = 'vec3(.36,.70,1.)',
  DEEP = 'vec3(.022,.17,1.)';
const S = 1 / 62;
export const common = `
float hh(vec3 p){p=fract(p*.3183099+.1);p*=17.;return fract(p.x*p.y*p.z*(p.x+p.y+p.z));}
float nn(vec3 x){vec3 i=floor(x),f=fract(x);f=f*f*(3.-2.*f);return mix(mix(mix(hh(i),hh(i+vec3(1,0,0)),f.x),mix(hh(i+vec3(0,1,0)),hh(i+vec3(1,1,0)),f.x),f.y),mix(mix(hh(i+vec3(0,0,1)),hh(i+vec3(1,0,1)),f.x),mix(hh(i+vec3(0,1,1)),hh(i+1.),f.x),f.y),f.z);}
// which half of the work this place belongs to: 0 = Claude, 1 = Codex
uniform float split;
float side(vec3 p){return smoothstep(-.17,.17,p.x*.55-p.y*.9-split+.26*(nn(p*3.1)-.5)+.12*(nn(p*8.)-.5));}
`;

export async function loadCortex(low) {
  const url = new URL(low ? './vendor/brain-low.bin' : './vendor/brain.bin', import.meta.url);
  const response = await fetch(url);
  if (!response.ok) throw Error('Could not load the brain surface');
  return decodeCortex(await response.arrayBuffer());
}
export function decodeCortex(buf) {
  const [n, ni] = new Uint32Array(buf, 0, 2);
  let o = 8;
  const pad = (x) => (x + 3) & ~3;
  const idx = new Uint32Array(buf, o, ni);
  o += ni * 4;
  const q16 = new Int16Array(buf, o, n * 3);
  o = pad(o + n * 6);
  const q8 = new Int8Array(buf, o, n * 3);
  o = pad(o + n * 3);
  const c8 = new Int8Array(buf, o, n);
  o = pad(o + n);
  const reg = Float32Array.from(new Uint8Array(buf, o, n));
  const p0 = Float32Array.from(q16, (x) => x / 250),
    n0 = Float32Array.from(q8, (x) => x / 127),
    cav = Float32Array.from(c8, (x) => x / 15);
  const pos = new Float32Array(n * 3),
    nor = new Float32Array(n * 3);
  for (let i = 0; i < n; i++) {
    const a = i * 3;
    pos[a] = -(p0[a + 1] + 14) * S;
    pos[a + 1] = (p0[a + 2] - 2) * S;
    pos[a + 2] = -p0[a] * S;
    nor[a] = -n0[a + 1];
    nor[a + 1] = n0[a + 2];
    nor[a + 2] = -n0[a];
  }
  const g = new T.BufferGeometry();
  g.setAttribute('position', new T.BufferAttribute(pos, 3));
  g.setAttribute('normal', new T.BufferAttribute(nor, 3));
  g.setAttribute('cav', new T.BufferAttribute(new Float32Array(cav), 1));
  g.setAttribute('reg', new T.BufferAttribute(new Float32Array(reg), 1));
  g.setIndex(new T.BufferAttribute(new Uint32Array(idx), 1));
  const nt = ni / 3,
    area = new Float64Array(nt);
  let tot = 0;
  const a = new T.Vector3(),
    b = new T.Vector3(),
    c = new T.Vector3();
  const outer = (i) => cav[i] < 1.4;
  for (let t = 0; t < nt; t++) {
    const i = idx[t * 3],
      j = idx[t * 3 + 1],
      k = idx[t * 3 + 2];
    a.fromArray(pos, i * 3);
    b.fromArray(pos, j * 3).sub(a);
    c.fromArray(pos, k * 3).sub(a);
    let w = b.cross(c).length();
    if (!outer(i)) w *= 0.06;
    if (reg[i] === 3) w *= 0.25;
    tot += w;
    area[t] = tot;
  }
  const pick = (rnd) => {
    const x = rnd() * tot;
    let lo = 0,
      hi = nt - 1;
    while (lo < hi) {
      const m = (lo + hi) >> 1;
      area[m] < x ? (lo = m + 1) : (hi = m);
    }
    return lo;
  };

  function point(rnd) {
    const t = 3 * pick(rnd),
      i = idx[t],
      j = idx[t + 1],
      k = idx[t + 2];
    let u = rnd(),
      v = rnd();
    if (u + v > 1) {
      u = 1 - u;
      v = 1 - v;
    }
    const coord = (axis) =>
      pos[3 * i + axis] * (1 - u - v) + pos[3 * j + axis] * u + pos[3 * k + axis] * v;
    return [coord(0), coord(1), coord(2), i];
  }
  return { point, geometry: g, nor, reg, cav };
}
export function surface(brain, g, U) {
  const vsShell = `attribute float cav,reg;varying vec3 vP,vN,vV;varying float vC,vR;void main(){vP=position;vC=cav;vR=reg;vN=normalize(normalMatrix*normal);vec4 m=modelViewMatrix*vec4(position,1.);vV=-m.xyz;gl_Position=projectionMatrix*m;}`;
  const fsShell = (
    back,
  ) => `precision highp float;varying vec3 vP,vN,vV;varying float vC,vR;uniform float shellAlpha;uniform float clock;uniform vec4 hot[8];uniform vec4 amber;${common}
 void main(){vec3 N=normalize(vN),V=normalize(vV);${back ? 'N=-N;' : ''}float nv=clamp(dot(N,V),0.,1.);
  float s=max(side(vP),step(1.5,vR)*(1.-smoothstep(1.2,2.5,split)));vec3 tint=mix(${ICE},${DEEP},s);
  float rim=pow(1.-nv,3.2),soft=pow(1.-nv,1.35);
  float vein=nn(vP*4.+vec3(0.,clock*.05,0.))*.65+nn(vP*11.)*.35;
  float deep=smoothstep(0.,4.,vC);                 // inside a fold
  float crown=1.-smoothstep(-2.6,.2,vC);              // top of a fold
  vec3 L=normalize(vec3(-.55,.75,.45));float wrap=clamp(dot(N,L)*.6+.4,0.,1.);
  float through=pow(clamp(dot(-V,normalize(vec3(.5,-.35,-.8))+N*.35),0.,1.),2.);
  float key=wrap*wrap*wrap;vec3 c=tint*(.0025+.016*key+.030*soft*vein*(.25+key)+.44*rim*(.07+1.5*key));c+=vec3(.55,.8,1.)*.34*pow(rim,1.6)*key*(1.-.55*s);
  c+=tint*.010*through*vein;c*=mix(1.,.16,deep);c+=tint*.012*crown*key;
  for(int i=0;i<8;i++){vec3 d=vP-hot[i].xyz;float q=dot(d,d);c+=hot[i].w*(tint*.55+.25)*(.34*exp(-q*70.)+.050*exp(-q*10.))*(.25+1.3*soft);}
  vec3 da=vP-amber.xyz;float qa=dot(da,da);c+=amber.w*vec3(1.,.42,.07)*(.42*exp(-qa*60.)+.07*exp(-qa*11.))*(.25+1.3*soft);
  ${back ? 'c*=.30;' : ''}
  if(vR>2.5)c*=smoothstep(-1.24,-.87,vP.y);
  gl_FragColor=vec4(c*shellAlpha,1.);}`;
  const mShell = (back) =>
    new T.ShaderMaterial({
      vertexShader: vsShell,
      fragmentShader: fsShell(back),
      uniforms: U,
      side: back ? T.BackSide : T.FrontSide,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: !back,
      depthFunc: T.LessEqualDepth,
    });
  const depth = new T.Mesh(g, new T.MeshBasicMaterial({ colorWrite: false, side: T.FrontSide }));
  depth.renderOrder = 1;
  const back = new T.Mesh(g, mShell(true));
  back.renderOrder = 0;
  const front = new T.Mesh(g, mShell(false));
  front.renderOrder = 3;
  brain.add(back, depth, front);
  {
    const pts = [],
      nr = [],
      ix = [],
      A = 36,
      Hh = 60;
    for (let j = 0; j <= Hh; j++) {
      const y = -0.92 - (j / Hh) * 2.6,
        rr = 0.085 + 0.05 * Math.exp(-j / 7) + 0.02 * Math.sin(j * 0.05),
        cx = 0.36 + 0.1 * Math.pow(j / Hh, 1.5);
      for (let i = 0; i <= A; i++) {
        const q = (i / A) * Math.PI * 2;
        pts.push(cx + Math.cos(q) * rr, y, Math.sin(q) * rr * 0.9);
        nr.push(Math.cos(q), 0, Math.sin(q));
        if (i < A && j < Hh) {
          const a = j * (A + 1) + i;
          ix.push(a, a + 1, a + A + 1, a + 1, a + A + 2, a + A + 1);
        }
      }
    }
    const gs = new T.BufferGeometry();
    gs.setAttribute('position', new T.BufferAttribute(new Float32Array(pts), 3));
    gs.setAttribute('normal', new T.BufferAttribute(new Float32Array(nr), 3));
    gs.setIndex(ix);
    const m = new T.Mesh(
      gs,
      new T.ShaderMaterial({
        uniforms: U,
        side: T.DoubleSide,
        transparent: true,
        blending: T.AdditiveBlending,
        depthWrite: false,
        vertexShader: vsShell
          .replace('attribute float cav,reg;', '')
          .replace('vC=cav;vR=reg;', 'vC=0.;vR=3.;'),
        fragmentShader: `varying vec3 vP,vN,vV;uniform float clock,shellAlpha;${common}void main(){float nv=abs(dot(normalize(vN),normalize(vV)));float f=smoothstep(-1.52,-.94,vP.y)*(1.-smoothstep(-1.12,-.92,vP.y));float flow=pow(.5+.5*cos(6.28318*(vP.y*.9-clock*.22)),5.);vec3 c=${DEEP}*(.006+.13*pow(1.-nv,2.6)+.07*flow)*f;gl_FragColor=vec4(c*shellAlpha,1.);}`,
      }),
    );
    m.renderOrder = 2;
    brain.add(m);
  }
}
export function air(scene, U, rnd) {
  const ND = 1500,
    gp = new Float32Array(ND * 3),
    gz = new Float32Array(ND);
  for (let i = 0; i < ND; i++) {
    gp.set([(rnd() - 0.5) * 13, (rnd() - 0.5) * 7, (rnd() - 0.62) * 9], i * 3);
    gz[i] = rnd();
  }
  const ga = new T.BufferGeometry();
  ga.setAttribute('position', new T.BufferAttribute(gp, 3));
  ga.setAttribute('seed', new T.BufferAttribute(gz, 1));
  const dust = new T.Points(
    ga,
    new T.ShaderMaterial({
      uniforms: U,
      transparent: true,
      blending: T.AdditiveBlending,
      depthWrite: false,
      depthTest: true,
      vertexShader: `attribute float seed;uniform float clock,px,focus;varying float vA;void main(){vec3 p=position;p.x+=.25*sin(clock*.05+seed*40.);p.y+=.2*sin(clock*.07+seed*70.);vec4 m=modelViewMatrix*vec4(p,1.);float cz=clamp(abs(-m.z-focus)*5.5,0.,46.);float s=(1.6+2.*seed)*(7./max(.6,-m.z));gl_PointSize=(s+cz)*px;vA=.70*s*s/((s+cz)*(s+cz))*(.4+.6*seed)*smoothstep(.5,1.6,-m.z);gl_Position=projectionMatrix*m;}`,
      fragmentShader: `varying float vA;void main(){float d=length(gl_PointCoord-.5)*2.;gl_FragColor=vec4(vec3(.22,.50,1.)*vA*smoothstep(1.,.7,d),1.);}`,
    }),
  );
  dust.renderOrder = 7;
  scene.add(dust);
  return dust;
}
