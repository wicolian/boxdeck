import * as T from './vendor/three.js';
const vs = `varying vec2 vUv;void main(){vUv=.5+.5*position.xy;gl_Position=vec4(position,1.);}`;
const down = `uniform sampler2D source;uniform vec2 d;varying vec2 vUv;void main(){vec3 c=texture2D(source,vUv).rgb*4.;
c+=texture2D(source,vUv+d).rgb+texture2D(source,vUv-d).rgb+texture2D(source,vUv+vec2(d.x,-d.y)).rgb+texture2D(source,vUv+vec2(-d.x,d.y)).rgb;
c+=2.*(texture2D(source,vUv+vec2(d.x,0.)).rgb+texture2D(source,vUv-vec2(d.x,0.)).rgb+texture2D(source,vUv+vec2(0.,d.y)).rgb+texture2D(source,vUv-vec2(0.,d.y)).rgb);gl_FragColor=vec4(c*.0625,1.);}`;
const comp = `varying vec2 vUv;uniform sampler2D s,b0,b1,b2,b3,b4,b5;uniform float bloom,exposure,defocus,clock,aspect,dim,air;uniform vec2 lamp;
float h(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
float n(vec2 p){vec2 i=floor(p),f=fract(p);f=f*f*(3.-2.*f);return mix(mix(h(i),h(i+vec2(1,0)),f.x),mix(h(i+vec2(0,1)),h(i+1.),f.x),f.y);}
float fbm(vec2 p){float a=.52,r=0.;for(int i=0;i<6;i++){r+=a*n(p);p=mat2(1.62,1.25,-1.25,1.62)*p+vec2(13.,4.);a*=.5;}return r;}
vec3 cub(sampler2D t,vec2 uv){vec2 z=vec2(textureSize(t,0)),p=uv*z-.5,f=fract(p),a=1.-f,a2=a*a,f2=f*f;vec2 w0=a2*a/6.,w1=(4.-6.*f2+3.*f2*f)/6.,w2=(4.-6.*a2+3.*a2*a)/6.,w3=f2*f/6.,g=w0+w1;vec2 l=(floor(p)-.5+w1/g)/z,k=(floor(p)+1.5+w3/(w2+w3))/z;
return mix(mix(texture2D(t,k).rgb,texture2D(t,vec2(l.x,k.y)).rgb,g.x),mix(texture2D(t,vec2(k.x,l.y)).rgb,texture2D(t,l).rgb,g.x),g.y);}
vec3 film(vec3 x){x=max(vec3(0.),x*exposure);vec3 c=clamp((x*(2.51*x+.03))/(x*(2.43*x+.59)+.14),0.,1.);return mix(12.92*c,1.055*pow(c,vec3(1./2.4))-.055,step(.0031308,c));}
void main(){vec3 a=texture2D(s,vUv).rgb,A=cub(b0,vUv),B=cub(b1,vUv),C=cub(b2,vUv),D=cub(b3,vUv),E=cub(b4,vUv),F=cub(b5,vUv);
 float k=defocus*4.;vec3 c=k<1.?mix(a,A,k):k<2.?mix(A,B,k-1.):k<3.?mix(B,C,k-2.):mix(C,D,min(k-3.,1.));
 c+=bloom*(A*.10+B*.10+C*.10+D*.12+E*.13+F*.16);
 vec2 p=(vUv-.5)*vec2(aspect,1.);vec2 q=p*1.7+vec2(.010,.004)*clock;
 float cl0=0.;float cl=fbm(q+1.3*fbm(q*1.2+vec2(0.,.006*clock)));cl=smoothstep(.42,1.05,cl);
 vec2 e=p-lamp;float near=exp(-1.5*dot(e,e));
 c+=air*cl*(.012+.17*near)*vec3(.045,.20,.72);
 c+=air*F*.35*cl;                                   // the haze is lit by the brain itself
 c*=mix(1.,.42,smoothstep(.45,1.15,length(p*vec2(.72,1.))));
 c*=dim;c=film(c);c+=(h(gl_FragCoord.xy+fract(clock)*61.)-.5)*.012;gl_FragColor=vec4(c,1.);}`;
export function post(r, low) {
  const rt = (depth, s = 0) =>
    new T.WebGLRenderTarget(1, 1, {
      type: r.extensions.has('EXT_color_buffer_float') ? T.HalfFloatType : T.UnsignedByteType,
      depthBuffer: depth,
      samples: s,
    });
  const beauty = rt(true),
    lv = Array.from({ length: 6 }, () => rt(false));
  const cam = new T.OrthographicCamera(-1, 1, 1, -1, 0, 1);
  const g = new T.BufferGeometry();
  g.setAttribute(
    'position',
    new T.BufferAttribute(new Float32Array([-1, -1, 0, 3, -1, 0, -1, 3, 0]), 3),
  );
  const mk = (f, u) => {
    const m = new T.ShaderMaterial({
      vertexShader: vs,
      fragmentShader: f,
      uniforms: Object.fromEntries(Object.entries(u).map(([k, v]) => [k, { value: v }])),
      depthTest: false,
      depthWrite: false,
      blending: T.NoBlending,
    });
    const o = new T.Mesh(g, m);
    o.frustumCulled = false;
    return {
      dispose() {
        m.dispose();
      },
      u: m.uniforms,
      draw(t) {
        r.setRenderTarget(t);
        r.render(o, cam);
      },
    };
  };
  const dn = mk(down, { source: null, d: new T.Vector2() });
  const out = mk(comp, {
    s: beauty.texture,
    ...Object.fromEntries(lv.map((l, i) => ['b' + i, l.texture])),
    bloom: 1,
    exposure: 1.1,
    defocus: 0,
    clock: 0,
    aspect: 1,
    dim: 1,
    air: 1,
    lamp: new T.Vector2(),
  });
  return {
    dispose() {
      dn.dispose();
      out.dispose();
      beauty.dispose();
      g.dispose();
      for (const level of lv) level.dispose();
    },
    u: out.u,
    resize(w, h) {
      beauty.setSize(w, h);
      out.u.aspect.value = w / h;
      for (const l of lv) {
        w = Math.ceil(w / 2);
        h = Math.ceil(h / 2);
        l.setSize(w, h);
      }
    },
    draw(scene, camera) {
      r.setRenderTarget(beauty);
      r.clear();
      r.render(scene, camera);
      let s = beauty;
      for (const l of lv) {
        dn.u.source.value = s.texture;
        dn.u.d.value.set(1.5 / s.width, 1.5 / s.height);
        dn.draw(l);
        s = l;
      }
      out.draw(null);
    },
  };
}
