import { afterEach, describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
const styles = ['design/tokens.css','styles.css','design/product.css','design/refinements.css','design/paper.css'].map(file=>readFileSync(`${process.cwd()}/src/${file}`,'utf8')).join('\n')

const style = document.createElement('style')
style.textContent = styles
document.head.append(style)

afterEach(() => { delete document.documentElement.dataset.theme; document.body.replaceChildren() })

// jsdom retains var() in computed colors; resolve the cascaded token explicitly.
function resolved(value: string): string {
  return value.replace(/var\((--[^)]+)\)/g, (_, token: string) => getComputedStyle(document.documentElement).getPropertyValue(token).trim())
}

function contrast(a: string, b: string) {
  function luminance(hex: string) {
    const rgb = hex.replace('#', '').match(/../g)!.map(channel => parseInt(channel, 16) / 255).map(channel => channel <= .04045 ? channel / 12.92 : ((channel + .055) / 1.055) ** 2.4)
    return rgb[0] * .2126 + rgb[1] * .7152 + rgb[2] * .0722
  }
  const values = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (values[0] + .05) / (values[1] + .05)
}

describe('actual theme stylesheet', () => {
  for(const theme of ['light','dark'])it(`${theme} keeps controls, secondary text and navigation readable`,()=>{
    document.documentElement.dataset.theme=theme
    const style=getComputedStyle(document.documentElement),token=(name:string)=>style.getPropertyValue(name).trim()
    expect(contrast(token('--control-fill'),token('--on-primary'))).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token('--ink-fill'),token('--on-ink'))).toBeGreaterThanOrEqual(4.5)
    for (const foreground of ['--primary', '--muted', '--teal', '--danger', '--amber']) {
      for (const background of ['--bg', '--surface', '--surface-subtle']) {
        expect(contrast(token(foreground), token(background))).toBeGreaterThanOrEqual(4.5)
      }
    }
    expect(contrast(token('--muted'),token('--surface'))).toBeGreaterThanOrEqual(4.5)
    expect(contrast(token('--rail-text'),token('--rail'))).toBeGreaterThanOrEqual(4.5)
  })

  it('uses neutral grays for dark interface surfaces and text', () => {
    document.documentElement.dataset.theme = 'dark'
    const style = getComputedStyle(document.documentElement)
    for (const name of ['--bg', '--surface', '--surface-subtle', '--surface-hover', '--border', '--border-strong', '--rule', '--text', '--muted', '--rail', '--rail-selected']) {
      const hex = style.getPropertyValue(name).trim()
      const channels = [1, 3, 5].map(start => parseInt(hex.slice(start, start + 2), 16))
      expect(Math.max(...channels) - Math.min(...channels), name).toBeLessThanOrEqual(6)
      expect(channels[1], name).toBeLessThanOrEqual(Math.max(channels[0], channels[2]))
    }
  })

  it('applies dark canvas and readable inherited text to headings, code and panel copy', () => {
    document.documentElement.dataset.theme = 'dark'
    const root = getComputedStyle(document.documentElement)
    expect(root.getPropertyValue('--bg').trim()).toBe('#161618')
    expect(root.getPropertyValue('--text').trim()).toBe('#ededee')
    expect(resolved(root.color)).toBe('#ededee')
    expect(resolved(root.background)).toBe('#161618')
    expect(resolved(getComputedStyle(document.body).background)).toBe('#161618')
    document.body.innerHTML = '<div class="app-shell"><section class="panel"><h2>任务路径</h2><code>https://example.test</code><p>正文与进度</p></section></div>'
    const panel = document.querySelector('.panel')!
    expect(resolved(getComputedStyle(panel).background)).toBe('#202022')
    for (const selector of ['h2', 'code', 'p']) expect(resolved(getComputedStyle(panel.querySelector(selector)!).color)).toBe('#ededee')
    expect(contrast(root.getPropertyValue('--text').trim(), root.getPropertyValue('--surface').trim())).toBeGreaterThan(4.5)
    expect(contrast(root.getPropertyValue('--muted').trim(), root.getPropertyValue('--surface').trim())).toBeGreaterThan(4.5)
  })

  it('restores the light canvas and dark text when returning to light mode', () => {
    document.documentElement.dataset.theme = 'light'
    const root = getComputedStyle(document.documentElement)
    expect(resolved(root.color)).toBe('#252720')
    expect(resolved(root.background)).toBe('#f6f4ee')
    expect(resolved(getComputedStyle(document.body).color)).toBe('#252720')
  })
})
