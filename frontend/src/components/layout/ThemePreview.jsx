// 缩略图仅包含内置矢量图形，不读取用户输入。工具栏与缩略图共用同一束分光。
function prismArt(night) {
  const ray = night ? '#f6fcff' : '#55729e';
  const edge = night ? '#d3eaff' : '#436595';
  const spectrum = night
    ? ['#ff6881', '#ff9f55', '#ffdd6a', '#70eab5', '#5ddaff', '#6999ff', '#be8afa']
    : ['#db4267', '#ec8235', '#e7b52e', '#22ad8a', '#0caddb', '#3766e3', '#9754e9'];
  const ref = id => `url(#prism${id})`;
  const rays = spectrum.map((color, j) => {
    const a = 39 + j * 1.15, b = 13 + j * 9.8;
    return `<path fill="${color}" d="M136 ${a} L253 ${b} L253 ${b+10} L136 ${a+1.22}Z"/>`;
  }).join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 252 88">
    <defs>
      <linearGradient id="prismGlass" x2=".82" y2="1">
        <stop stop-color="#ffffff"/><stop offset=".25" stop-color="#9ed2ff" stop-opacity=".57"/>
        <stop offset=".53" stop-color="${night?'#173670':'#ebf6ff'}" stop-opacity=".24"/>
        <stop offset=".74" stop-color="#a398ff" stop-opacity=".45"/><stop offset="1" stop-color="#ebfaff"/>
      </linearGradient>
      <linearGradient id="prismEdge" x2="1" y2=".25">
        <stop stop-color="#5ecdf7"/><stop offset=".45" stop-color="#ffffff"/><stop offset="1" stop-color="#8f72ec"/>
      </linearGradient>
      <linearGradient id="prismFade">
        <stop stop-color="white" stop-opacity="0"/><stop offset=".32" stop-color="white"/>
        <stop offset=".68" stop-color="white"/><stop offset="1" stop-color="white" stop-opacity="0"/>
      </linearGradient>
      <mask id="prismMask"><rect width="252" height="88" fill="${ref('Fade')}"/></mask>
      <radialGradient id="prismHalo"><stop stop-color="${night?'#6594f6':'#ffffff'}" stop-opacity=".5"/><stop offset="1" stop-color="#669df6" stop-opacity="0"/></radialGradient>
    </defs>
    <ellipse cx="119" cy="45" rx="85" ry="44" fill="${ref('Halo')}"/>
    <g mask="${ref('Mask')}">
      <path d="M0 60L95 42" stroke="${ray}" stroke-opacity=".18" stroke-width="6"/>
      <path d="M0 60L95 42" stroke="${ray}" stroke-width="2"/>
      <g opacity="${night ? .88 : .78}">${rays}</g>
    </g>
    <path d="M115 9L153 73H77Z" fill="${ref('Glass')}" stroke="${edge}" stroke-width="2"/>
    <path d="M115 9L133 15 168 70 153 73Z" fill="${ref('Edge')}" fill-opacity=".42" stroke="${edge}" stroke-opacity=".75"/>
    <path d="M84 69L115 17 146 69Z" fill="none" stroke="${ref('Edge')}" stroke-width="1.2"/>
    <path d="M77 73L116 60 153 73 115 9 116 60Z" fill="${edge}" fill-opacity=".14"/>
    <path d="M94 42L137 39 137 48Z" fill="${ref('Edge')}" opacity=".85"/>
    <path d="M77 73L115 9 153 73Z" stroke="${night?ref('Edge'):'#4967aa'}" stroke-width="${night?1.5:2.2}" fill="none"/>
    <path d="M94 35V49M87 42H101M136 36V50M129 43H143" stroke="white" opacity=".88"/>
  </svg>`;
}

// 用不同的地形、光线和剪影区分各个主题。
const scenes = {
  default: ['b9c4ff f8edff 9094ee 646ad8 4146ac','171e52 706bd7 494395 393887 252760'],
  mist: ['98cded f1f8ff 83b1d6 5185bc 264b88','15274e 5485bb 304f89 203866 122342'],
  pine: ['93cbbe fdf1c9 70b29c 338772 125549','0b201b 2a6354 1d4a3f 13352c 0b1f1a'],
  moss: ['b7d29b f4f7e6 88b068 527f3c 2a4c21','121f11 3e5b2c 2b4320 1e3116 111d0d'],
  clay: ['f5b36e fbe8b0 de975c c26237 894226','3d2334 d97e58 944c43 723935 432124'],
  coral: ['f5a695 fde8de e57d6e bf4d45 7f2b27','331819 b5544e 7c3433 542223 2e1314'],
  iris: ['c1a9e8 f9d5e3 b889cf 7852b6 513979','251538 a76fbc 693f92 462c64 2b193e'],
  graphite: ['ced3d6 f5f1e9 9b9fa8 686d76 333940','090e16 475363 38424f 222a33 10151d'],
  basalt: ['d5d7dc f7ece2 9a9da6 5d616b 2c2f36','14171c 6e3f28 45322b 2a2b31 17191d'],
  dusk: ['9eb0cf f5e7d0 7488ad 445678 222d44','111624 6e5a3b 3c435a 252c3e 141926'],
  sea: ['6ac3ed e4faff 4bb3cd 1688b5 075178','09192b 1d6b8f 164e6e 103852 0a2033'],
  sakura: ['ed92ad ffe7dd ef9bb3 c66081 823753','401b3f c36b8c 9e527b 77314e 431b34'],
  wheat: ['f0de9a fbf5df ceb76a 9c8539 5e4f20','26251b c99336 917127 5e5520 33321e'],
  aurora: ['5361c8 d4e1ff 4c4ca5 313774 18264b','070c2c 39398a 332966 191f4d 080e28']
};

function picture(id, night) {
  const [sky, haze, far, mid, near] = scenes[id][night ? 1 : 0].split(' ').map(v => '#' + v);
  const shape=(fill,d)=>`<path fill="${fill}" d="${d}"/>`;
  const disk=(x,y,r)=>`<circle cx="${x}" cy="${y}" r="${r}" fill="${night?'#fff9dc':'#fff6d4'}"/>`;
  const pine=(x,y,s)=>`<path transform="translate(${x} ${y}) scale(${s})" fill="${near}" d="M0-28 6-13 3-14 9-5 5-7 11 0H-11L-6-7-9-5-3-14-6-13Z"/>`;
  const art = {
    default: () => shape(far,'M0 65 Q26 30 55 40T144 17V88H0Z')+shape(mid,'M0 35C45 42 64 83 144 34V88H0Z')+shape(near,'M0 66Q45 93 92 63T144 52V88H0Z')+
    '<path transform="translate(51 18) scale(1.75)" d="M19 2.5H12C4 2.5 4 10.4 13 12.2C21 13.8 20 21.5 12 21.5H5" fill="none" stroke="white" stroke-width="5" stroke-linecap="round"/>',
    mist: () => disk(51,28,14)+shape(far,'M0 43 35 33 59 47 104 32 144 41V58H0Z')+
    shape(mid,'M0 49H144V88H0Z')+shape(near,'M0 64Q15 69 56 66T144 46V88H0Z M103 28H109L112 58H100Z M98 28L106 21 114 28Z')+
    '<path d="M19 54h45m-34 5h24m50-29h4" fill="none" stroke="#fff6df" stroke-width="2"/>',
    pine: () => disk(91,31,16)+shape(far,'M0 44 32 28 67 47 99 39 144 28V88H0Z')+
    shape(mid,'M0 38Q20 41 53 56T144 37V88H0Z')+shape(near,'M0 53Q24 52 68 71T144 58V88H0Z')+
    pine(17,63,1.65)+pine(40,65,1.03)+pine(122,72,.85)+pine(136,69,1.25),
    moss: () => disk(42,27,13)+shape(far,'M0 48Q38 26 78 44T144 34V88H0Z')+
    shape(mid,'M0 58Q44 38 96 56T144 48V88H0Z')+shape(near,'M0 68Q52 55 104 70T144 62V88H0Z')+
    `<path d="M22 72Q28 52 38 40M28 58L21 55M31 52L38 51M118 74Q112 52 102 38M112 58L119 54M109 51L102 49" fill="none" stroke="${night?'#a9d15e':'#d7e7bf'}" stroke-width="2" stroke-linecap="round" opacity=".82"/>`,
    clay: () => disk(83,33,19)+shape(far,'M0 29Q32 44 73 46T144 33V88H0Z')+
    shape(mid,'M0 73C50 67 54 24 144 53V88H0Z')+shape(near,'M0 44C33 44 42 55 85 64T144 60V88H0Z'),
    coral: () => disk(104,31,15)+shape(far,'M0 50Q42 36 86 48T144 42V88H0Z')+
    shape(mid,'M0 60Q32 54 70 61T144 56V88H0Z')+
    shape(near,'M0 68Q26 50 48 68Q66 56 84 68T144 64V88H0Z M18 68C18 52 36 52 36 68H29C29 59 25 59 25 68Z'),
    iris: () => disk(55,31,17)+shape(far,'M0 57L36 43 48 47 95 24 144 57V88H0Z')+
    shape(mid,'M0 34L28 44 69 63 103 44 144 39V88H0Z')+
    shape(near,'M0 52Q43 77 76 60L144 42V88H0Z')+
    '<path d="M94 15v13m-6-6h12M113 27v7m-4-3h7" stroke="#fff" stroke-width="2"/>',
    graphite: () => disk(100,25,13)+shape(far,'M0 41L25 19 60 51 81 35 126 62 144 47V88H0Z')+
    shape(mid,'M0 30 38 61 66 34 104 64 144 35V88H0Z')+
    shape(near,'M0 63 28 51 60 77 116 40 144 52V88H0Z'),
    basalt: () => `<circle cx="74" cy="36" r="18" fill="${night?'#f0915a':'#e87d44'}" opacity="${night?.78:.72}"/>`+
    shape(far,'M0 52L34 30 62 46 84 26 116 48 144 36V88H0Z')+
    shape(mid,'M0 58L42 40 74 55 108 38 144 54V88H0Z')+
    shape(near,'M0 68L36 54 78 72 118 56 144 66V88H0Z')+
    `<path d="M58 46Q74 41 90 48" fill="none" stroke="${night?'#f6b07c':'#f59e67'}" stroke-width="2" stroke-linecap="round" opacity=".85"/>`,
    dusk: () => `<circle cx="98" cy="27" r="14" fill="${night?'#e8b15c':'#f4cf7a'}"/>`+
    shape(far,'M0 56L32 28 58 48 92 20 124 46 144 34V88H0Z')+
    shape(night?'#e8b15c':'#fff4d6','M92 20L103 32 95 30 92 34 86 29Z')+
    shape(mid,'M0 54L44 38 78 58 114 40 144 56V88H0Z')+
    shape(near,'M0 68L40 56 84 74 126 58 144 68V88H0Z'),
    sea: () => disk(104,28,13)+shape(far,'M0 45Q37 40 82 46T144 42V88H0Z')+
    shape(mid,'M0 58Q26 48 64 57T144 50V88H0Z')+
    shape('#fff8e4','M67 12V50H41Z M71 24V50H89Z')+shape(near,'M37 53H93L84 60H44Z M0 70Q38 61 78 69T144 64V88H0Z'),
    sakura: () => disk(96,37,19)+shape(far,'M0 69Q45 62 64 69T144 46V88H0Z')+
    shape(mid,'M0 54Q46 72 79 70T144 60V88H0Z')+shape(near,'M0 0H9Q14 24 63 20L91 7 66 23 34 27 49 49 25 27 0 16Z')+
    '<g fill="#ffd1e0"><circle cx="10" cy="23" r="13"/><circle cx="45" cy="22" r="9"/><circle cx="61" cy="14" r="11"/><circle cx="34" cy="12" r="11"/><circle cx="25" cy="37" r="10"/><circle cx="55" cy="44" r="4"/><circle cx="69" cy="60" r="3"/></g>',
    wheat: () => disk(97,26,16)+shape(far,'M0 37Q34 33 70 45T144 40V88H0Z')+
    shape(mid,'M0 76Q50 42 144 46V88H0Z')+shape(near,'M0 50Q68 52 144 88H0Z M39 57L45 31H50L56 57Z')+
    '<path d="M30 13L65 46 M64 12L31 46" stroke="'+near+'" stroke-width="5"/><circle cx="47" cy="29" r="4" fill="#fff6cd"/>',
    aurora: () => '<defs><linearGradient id="aura"><stop stop-color="#76deff"/><stop offset=".42" stop-color="#62ffd2"/><stop offset="1" stop-color="#bd75ff"/></linearGradient></defs>'+
    shape('url(#aura)','M-3 10Q44 65 80 25T154 18V37Q117 14 76 44T-3 24Z')+
    shape(far,'M0 69 30 49 47 60 80 49 96 55 118 39 144 64V88H0Z')+
    shape(mid,'M0 50 48 70 72 65 99 75 144 52V88H0Z')+shape(near,'M0 65 48 77 93 81 144 69V88H0Z')
  }[id]();
  const stars=night?'<path fill="#fff" d="M12 12h2v2h-2zm16 10h1v1h-1zm41-12h2v2h-2zm-26 2h1v1h-1zm78 4h2v2h-2zm-38 4h1v1h-1z"/>':'';
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 144 88" preserveAspectRatio="xMidYMid slice" aria-hidden="true">
    <defs><linearGradient id="sky${id}" x2="0" y2="1"><stop stop-color="${sky}"/><stop offset=".75" stop-color="${haze}"/></linearGradient></defs>
    <rect width="144" height="88" fill="url(#sky${id})"/>${stars}${art}</svg>`;
}

const svgUrl = (svg) => 'data:image/svg+xml,' + encodeURIComponent(svg);

// eslint-disable-next-line react-refresh/only-export-components
export const PRISM_IMAGE = {
  light: svgUrl(prismArt(false)),
  dark: svgUrl(prismArt(true))
};

const ThemePreview = ({ id, mode }) => (
  <img alt="" draggable={false} src={id === 'prism' ? PRISM_IMAGE[mode] : svgUrl(picture(id, mode === 'dark'))} />
);

export default ThemePreview;
