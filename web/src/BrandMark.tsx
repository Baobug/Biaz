const brandMarkSource = '/brand/baize-cinnabar-c-v1.png'

export default function BrandMark({size=40}:{size?:number}) {
 return <img className="brand-mark" src={brandMarkSource} width={size} height={size} alt="" aria-hidden="true" draggable={false}/>
}
