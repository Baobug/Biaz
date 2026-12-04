import type { CSSProperties } from 'react'
const paths: Record<string, string> = {
  minus: 'M5 12h14', expand: 'M8 3H3v5 M16 3h5v5 M3 16v5h5 M21 16v5h-5', collapse: 'M3 8h5V3 M16 3v5h5 M8 21v-5H3 M21 16h-5v5', fit: 'M8 3H3v5 M16 3h5v5 M3 16v5h5 M21 16v5h-5 M8 8h8v8H8z', locate: 'M12 2v3 M12 19v3 M2 12h3 M19 12h3 M12 5a7 7 0 1 0 0 14 7 7 0 0 0 0-14 M12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4', hand: 'M8 12V5a2 2 0 0 1 4 0v6 M12 6a2 2 0 0 1 4 0v5 M16 8a2 2 0 0 1 4 0v7c0 4-2 7-6 7h-2c-2 0-4-1-5-3l-4-6a2 2 0 0 1 3-2l2 2',
  user: 'M12 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8 M4 21v-3a5 5 0 0 1 5-5h6a5 5 0 0 1 5 5v3',
  copy: 'M8 8h13v13H8z M3 16V3h13', edit: 'M4 20l4-1L20 7l-3-3L5 16z M14 7l3 3', trash: 'M3 6h18 M9 6V3h6v3 M6 6l1 15h10l1-15 M10 10v7 M14 10v7',
  grid: 'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
  folder: 'M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v10H3z',
  route: 'M6 4a2 2 0 1 0 0 4 2 2 0 0 0 0-4 M18 16a2 2 0 1 0 0 4 2 2 0 0 0 0-4 M8 6h7a4 4 0 0 1 0 8H9a3 3 0 0 0 0 6h7',
  radar: 'M12 3a9 9 0 1 0 9 9 M12 7a5 5 0 1 0 5 5 M12 12l8-8 M15 4h5v5',
  box: 'M12 3l9 5-9 5-9-5z M3 8v9l9 5 9-5V8 M12 13v9 M7 5.8l10 5.5',
  book: 'M3 4h6a4 4 0 0 1 3 2 4 4 0 0 1 3-2h6v15h-6a4 4 0 0 0-3 2 4 4 0 0 0-3-2H3z M12 6v15',
  phone: 'M8 2h8a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2 M10 5h4 M11 19h2',
  shop: 'M3 9l2-6h14l2 6 M3 9v3a3 3 0 0 0 6 0 3 3 0 0 0 6 0 3 3 0 0 0 6 0V9z M5 15v6h14v-6 M10 21v-5h4v5',
  settings: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8 M10 2h4l1 3 3-1 3 4-2 3 2 3-3 4-3-1-1 3h-4l-1-3-3 1-3-4 2-3-2-3 3-4 3 1z',
  plus: 'M12 5v14 M5 12h14', arrow: 'M5 12h14 M14 7l5 5-5 5', chevron: 'M9 5l7 7-7 7', check: 'M5 12l4 4L19 6',
  close: 'M6 6l12 12 M18 6L6 18', search: 'M10 3a7 7 0 1 0 0 14 7 7 0 0 0 0-14 M15 15l6 6',
  sun: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8 M12 2v2 M12 20v2 M2 12h2 M20 12h2 M5 5l1 1 M18 18l1 1 M5 19l1-1 M18 6l1-1',
  moon: 'M21 13A9 9 0 0 1 11 3a9 9 0 1 0 10 10', menu: 'M4 6h16 M4 12h16 M4 18h16',
  pause: 'M7 4h3v16H7z M14 4h3v16h-3z', play: 'M8 4l13 8-13 8z', stop: 'M6 6h12v12H6z', refresh: 'M20 7v5h-5 M4 17v-5h5 M5 7a8 8 0 0 1 14-1l1 6 M4 12l1 6a8 8 0 0 0 14-1',
  shield: 'M12 2l9 4v6c0 5-9 10-9 10S3 17 3 12V6z M8 12l3 3 5-6',
  code: 'M8 5l-6 7 6 7 M16 5l6 7-6 7 M14 3l-4 18', bolt: 'M13 2L4 14h7l-1 8 10-13h-7z',
  file: 'M5 2h9l5 5v15H5z M14 2v6h5 M8 13h8 M8 17h6', upload: 'M12 16V3 M7 8l5-5 5 5 M3 16v5h18v-5',
  download: 'M12 3v13 M7 11l5 5 5-5 M3 17v4h18v-4', clock: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18 M12 7v5l3 2',
  link: 'M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2 M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2',
  info: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18 M12 11v6 M12 7h.01',
  lock: 'M5 10h14v11H5z M8 10V6a4 4 0 0 1 8 0v4 M12 14v3',
  chat: 'M4 3h16v14H9l-5 4z M8 8h8 M8 12h5', send: 'M22 2L9 15 M22 2l-6 20-7-7-7-7z',
  activity: 'M2 12h5l3-9 4 18 3-9h5', globe: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18 M3 12h18 M12 3a18 18 0 0 1 0 18 18 18 0 0 1 0-18',
}
export function Icon({ name, size = 20, className = '', style }: { name: string; size?: number; className?: string; style?: CSSProperties }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className={className} style={style}><path d={paths[name] || paths.box}/></svg>
}
