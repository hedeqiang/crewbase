// A frame is a pure function of the project, its playhead and decoded pixels.
// No timers, navigation, DOM markup from the project or third-party assets.
function studio(width, height, project) {
  const canvas = document.createElement("canvas")
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext("2d", {alpha: false, willReadFrequently: true})
  const scale = Math.min(width, height) / 1080
  const W = width / scale, H = height / scale, portrait = H >= W
  const dark = project.theme === "dark", ink = dark ? "#f4faff" : "#142627"
  const muted = dark ? "#c3d2d9" : "#465960", accent = project.accent
  const ease = t => 1 - Math.pow(1 - Math.max(0, Math.min(1, t)), 3)
  const font = (size, weight) => {
    ctx.font = weight + " " + size + 'px system-ui,"PingFang SC","Microsoft YaHei","Noto Sans CJK SC",sans-serif'
  }
  function box(x, y, w, h, r, color) {
    ctx.beginPath()
    ctx.roundRect(x, y, w, h, r)
    ctx.fillStyle = color
    ctx.fill()
  }
  function label(str, x, y, maxWidth, size, color, weight=520) {
    ctx.fillStyle = color
    font(size, weight)
    ctx.fillText(str, x, y, maxWidth)
  }
  // Keep all copy visible. Reject overflow rather than silently discarding it.
  const segmenter = new Intl.Segmenter(undefined, {granularity:"word"})
  function wrap(text, size, weight, w) {
    font(size, weight)
    const lines = []
    if (!text) return lines
    for (const line of text.split("\n")) {
      const measured = ctx.measureText(line).width
      const target = Math.min(w, 1.11 * measured / Math.max(1, Math.ceil(measured/w)))
      let row = ""
      for (const {segment} of segmenter.segment(line)) {
        if (ctx.measureText(row + segment).width > target && row.trim() && !/^[，。；：！？、）》」』,.!?;:]/u.test(segment)) {
          lines.push(row.trim())
          row = ""
        }
        row += segment
      }
      lines.push(row.trim())
    }
    return lines
  }
  function copy(s, x, y, w, h, size, t, over) {
    let heads, body, small, total
    for (;;) {
      small = Math.max(30, size * .46)
      heads = wrap(s.title, size, 720, w)
      body = wrap(s.text, small, 480, w)
      total = heads.length * size * 1.22 + body.length * small * 1.5 + (body.length && heads.length ? 34 : 0)
      if (total <= h) break
      size -= 4
      if (size < 38) throw Error("Shorten the scene text for this layout")
    }
    const enter = ease(.36 + t * 2)
    ctx.save()
    ctx.globalAlpha = enter
    ctx.translate(0, (1-enter)*45)
    let top = y + (h-total)/2
    ctx.textBaseline = "top"
    for (const line of heads) {
      label(line, x, top, w, size, over ? "white" : ink, 720)
      top += size * 1.22
    }
    if (heads.length) top += 34
    for (const line of body) {
      label(line, x, top, w, small, over ? "#f2f5fa" : muted, 480)
      top += small * 1.5
    }
    ctx.restore()
  }
  function chart(bars, x, y, w, h, t) {
    const max = Math.max(...bars.map(b=>b.value)) || 1
    const step = Math.min(125, (h-72)/bars.length)
    const start = y + (h-bars.length*step)/2
    box(x,y,w,h,38,dark?"#ffffff10":"#ffffffc9")
    for (const [i,b] of bars.entries()) {
      const v = ease((t - i*.055) / .85), top = start + step * i + step*.40
      label(b.label,x+44,top,w*.55,32,ink,600)
      const n = b.value.toLocaleString(undefined,{maximumFractionDigits:6})
      ctx.textAlign="right"
      label(n,x+w-44,top,w*.33,32,ink,650)
      ctx.textAlign="left"
      box(x+44,top+19,w-88,18,9,dark?"#ffffff22":"#102b3014")
      if (b.value && v) box(x+44,top+19,(w-88)*v*b.value/max,18,9,accent)
    }
  }
  let image
  function footage(s,x,y,w,h,t,full) {
    const [cx,cy,cw,ch] = s.crop?.length ? s.crop : [0,0,image.width,image.height]
    if (cx+cw > image.width || cy+ch > image.height) throw Error("Crop exceeds source "+image.width+"x"+image.height)
    const factor = (full ? Math.max : Math.min)(w/cw,h/ch)
    const dw = cw*factor, dh = ch*factor, left=x+(w-dw)/2, top=y+(h-dh)/2
    ctx.save()
    if (!full) {
      ctx.shadowColor="#0b344432"
      ctx.shadowBlur=46*scale
      ctx.shadowOffsetY=18*scale
      box(left-10, top-10, dw+20, dh+20, 32, "#ffffffbe")
      ctx.shadowColor="transparent"
      box(left, top, dw, dh, 22, "#fff")
      ctx.clip()
    }
    ctx.drawImage(image,cx,cy,cw,ch,left,top,dw,dh)
    for (const mark of s.markers || []) {
      const dt=(t-mark.at)/.65
      if (dt<0 || dt>=1) continue
      ctx.beginPath()
      ctx.arc(left+mark.x*dw,top+mark.y*dh,16+32*ease(dt),0,2*Math.PI)
      ctx.globalAlpha=1-dt
      ctx.strokeStyle=accent
      ctx.lineWidth=6
      ctx.stroke()
      ctx.fillStyle=accent+"42"
      ctx.fill()
    }
    ctx.restore()
  }
  window.renderFrame = async (index, frame, url) => {
    const s = project.scenes[index], t = frame/project.fps
    if (url) {
      image = new Image()
      image.src = url
      await image.decode()
    }
    ctx.setTransform(scale,0,0,scale,0,0)
    ctx.imageSmoothingQuality = "high"
    ctx.fillStyle = dark ? "#0b1720" : "#f7f8f4"
    ctx.fillRect(0,0,W,H)
    if (s.layout==="canvas") {
      // A blank stage for custom animated layers.
    } else if (s.layout==="full") {
      footage(s,0,0,W,H,t,true)
      if (s.title || s.text) {
        const shade=ctx.createLinearGradient(0,H*.4,0,H)
        shade.addColorStop(0,"#00000000")
        shade.addColorStop(1,"#000000ed")
        ctx.fillStyle=shade
        ctx.fillRect(0,H*.4,W,H*.6)
        copy(s,76,H*.61,W-152,H*.35,68,t,true)
      }
    } else {
      const x = W*.86, y = H*.46+50*Math.sin(t*.72)
      const glow=ctx.createRadialGradient(x,y,0,x,y,W*.76)
      glow.addColorStop(0,accent+(dark?"84":"54"))
      glow.addColorStop(1,accent+"00")
      ctx.fillStyle=glow
      ctx.fillRect(0,0,W,H)
      const pad = 76, hasCopy = s.title || s.text
      const visual = !!s.source || !!s.bars?.length
      box(pad,82,14,40,7,accent)
      label(project.title,pad+36,115,W-2*pad-220,36,ink,650)
      ctx.textAlign="right"
      label(String(index+1).padStart(2,"0")+" / "+String(project.scenes.length).padStart(2,"0"),W-pad,115,184,28,muted)
      ctx.textAlign="left"
      let room = H-250, cardY = 163
      // Keep a wide demo clip and its caption together on a tall screen.
      if (s.source && portrait && hasCopy && H>W) {
        const aspect = s.crop?.length ? s.crop[2]/s.crop[3] : image.width/image.height
        const compact = Math.min(room, Math.max(935, 449+(W-2*pad)/aspect))
        cardY += (room-compact)*.45
        room = compact
      }
      if (!visual) copy(s,pad,cardY,W-pad*2,room,112,t,false)
      else {
        const split = portrait ? room*(W===H ? .29 : .35) : W*.31
        if (hasCopy) copy(s,pad,cardY,portrait?W-2*pad:split-pad,portrait?split:room,portrait?72:83,t,false)
        const shift=hasCopy ? split+40 : 0
        const area=[pad+(portrait?0:shift),cardY+(portrait?shift:0),W-pad*2-(portrait?0:shift),room-(portrait?shift:0)]
        if (s.source) footage(s,...area,t,false)
        else chart(s.bars,...area,t)
      }
      const step=(W-2*pad+10)/project.scenes.length
      for(let i=0;i<project.scenes.length;i++){
        box(pad+step*i,H-60,step-10,6,3,dark?"#ffffff33":"#14262719")
        if(i<=index) box(pad+step*i,H-60,(step-10)*(i===index?(frame+1)/Math.round(s.seconds*project.fps):1),6,3,accent)
      }
    }
    for (const layer of s.layers || []) {
      if (t < layer.at || (layer.until && t >= layer.until)) continue
      const v = ease((t-layer.at)/(layer.duration || .5))
      const x = (layer.x+v*layer.dx)*W, y = (layer.y+v*layer.dy)*H
      const w = W*layer.w, h = H*layer.h
      ctx.save()
      ctx.globalAlpha=layer.fade ? v : 1
      if (layer.type==="text") {
        ctx.textBaseline="middle"
        ctx.textAlign="center"
        label(layer.text,x,y,w,h,layer.color,650)
      } else if (layer.type==="ellipse") {
        ctx.fillStyle=layer.color
        ctx.beginPath()
        ctx.ellipse(x,y,w/2,h/2,0,0,Math.PI*2)
        ctx.fill()
      } else box(x-w/2,y-h/2,w,h,Math.min(w,h)*.12,layer.color)
      ctx.restore()
    }
    return canvas.toDataURL("image/jpeg",.95).split(",")[1]
  }
}
