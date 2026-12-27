from run import *
D=sys.argv[1]; q=sys.argv[2]; only=sys.argv[3:]
os.makedirs(f'{D}/layers',exist_ok=True); names=only or sh('_list '+D).split()
js=[]
for n in names:
    if n=='small': p='A brand-new tiny app icon of the SAME character as in image 1, head only, designed to stay readable at 24 pixels: front view, centred, filling the frame, big simple flat shapes, no thin lines, no small details, strong contrast, two very large dark eyes with one white dot each, simple hair that leaves the face open, keep only the one or two most recognisable features, a hint of the collar at the bottom. Fully transparent background, no text.'; sz='1024x1024'
    else: p="Image 1 is a finished character illustration. Output ONE separated paint layer from it, exactly like an artist's layered source file: "+sh('_what '+D+' '+n)+" Keep the same canvas, the same position, scale, colours, line art and shading as in image 1, so the layer lines up when placed on top of image 1. Everything that does not belong to this layer is fully transparent, with crisp clean alpha edges, no shadow, no glow, no text."; sz='1536x1024'
    p=p.replace('is background.','is transparent.')
    js.append((n,p,[f'{D}/base.png'],f'{D}/layers/{n}.png',dict(model='sunburst',size=sz,quality=q,background='transparent',output_format='png')))
many(js,24)
