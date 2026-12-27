import sharp from 'sharp'
import {mkdir} from 'node:fs/promises'
import {join,parse} from 'node:path'

const [folder,...files]=process.argv.slice(process.argv[2]==='--white'?3:2)
if(!files.length) throw Error('Usage: node frame.mjs [--white] output-directory logo.png [more logos...]')
await mkdir(folder,{recursive:true})
const svg=(w,h,body)=>Buffer.from(`<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}">${body}</svg>`)
const circle=(r,c)=>`<circle cx="512" cy="512" r="${r}" fill="${c}"/>`
const colors=['#4285ff','#15b477','#ffbb0b','#ff5046']
function ring(split){
 const point=a=>[512+480*Math.cos(a*Math.PI/180),512+480*Math.sin(a*Math.PI/180)].join(' ')
 const stops=[-44,51,146,200,316],gap=split?4.7:0
 return colors.map((c,i)=>`<path d="M${point(stops[i]+gap)} A480 480 0 0 1 ${point(stops[i+1]-gap+0.15)}" fill="none" stroke="${c}" stroke-width="58" stroke-linecap="${split?'round':'butt'}"/>`).join('')
}
const badge=`<g transform="translate(760 760)">
<circle r="159" fill="white"/><circle r="141" fill="#17233c"/>
<path stroke="white" stroke-width="16" d="M0 -38V-80"/><circle cy="-80" r="17" fill="white"/>
<rect x="-93" y="-49" width="186" height="122" rx="43" fill="white"/>
<g fill="#17233c"><rect x="-49" y="-11" width="29" height="48" rx="14"/><rect x="20" y="-11" width="29" height="48" rx="14"/></g></g>`

const white=process.argv[2]==='--white'
function whiteRing(i){
 const palettes=[['#3535ce','#7673ff','#16c8db'],['#07655f','#05a59c','#5bdbba'],['#9434b7','#f44c78','#ffa244']]
 const [a,b,c]=palettes[i]
 const pt=t=>[512+477*Math.cos(t*Math.PI/180),512+477*Math.sin(t*Math.PI/180)].join(' ')
 const arc=(x,y,color)=>'<path d="M'+pt(x)+' A477 477 0 '+(y-x>180?1:0)+' 1 '+pt(y)+'" stroke="'+color+'" stroke-width="60" fill="none" stroke-linecap="round"/>'
 const grad='<defs><linearGradient id="g" x1="0" y1="1" x2="1" y2="0"><stop stop-color="'+a+'"/><stop offset=".54" stop-color="'+b+'"/><stop offset="1" stop-color="'+c+'"/></linearGradient></defs>'
 return grad+(i===0?arc(-35,251,'url(#g)')+arc(262,314,c):i===1?arc(-34,104,a)+arc(115,211,b)+arc(222,315,c):arc(-30,302,'url(#g)')+'<circle cx="'+pt(316).split(' ')[0]+'" cy="'+pt(316).split(' ')[1]+'" r="32" fill="'+c+'"/>')
}
for(const file of files){
 const name=parse(file).name
 const logo=await sharp(file).rotate().resize(844,844,{fit:'cover'}).png().toBuffer()
 const clipped=await sharp(logo).composite([{input:svg(844,844,'<circle cx="422" cy="422" r="422" fill="white"/>'),blend:'dest-in'}]).png().toBuffer()
 const layers=[]
 for(const [i,style] of (white?['iris','jade','dawn']:['orbit','pulse','bot']).entries()){
  const icon=await sharp(svg(1024,1024,circle(510,'white'))).composite([{input:clipped,left:90,top:90},{input:svg(1024,1024,white?whiteRing(i):ring(i===1)+(i===2?badge:''))}]).png().toBuffer()
  await sharp(icon).toFile(join(folder,name+'-'+style+'.png'))
  const x=180+i*320
  for(const [size,y] of [[232,40],[48,350],[32,430]]){
   layers.push({input:await sharp(icon).resize(size).png().toBuffer(),left:x-size/2,top:y})
  }
  layers.push({input:svg(300,40,`<text x="150" y="26" text-anchor="middle" font-family="sans-serif" font-size="18" font-weight="bold" fill="#22334a">${'ABC'[i]}  /  ${style.toUpperCase()}</text>`),left:x-150,top:281})
 }
 await sharp(svg(1000,492,'<rect width="1000" height="492" fill="#f6f8fc"/><rect y="336" width="1000" height="76" fill="white"/><rect y="412" width="1000" height="80" fill="#192130"/>')).composite(layers).png().toFile(join(folder,name+'-preview.png'))
}
