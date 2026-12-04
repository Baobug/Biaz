import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import DownloadSourceSettings from './DownloadSourceSettings'

afterEach(()=>vi.unstubAllGlobals())
const response=(body:unknown,status=200)=>new Response(JSON.stringify(body),{status})

it('loads and saves the source without applying an unsaved selection',async()=>{
  const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>response({mode:init?.method==='PUT'?'official':'mirror'}))
  vi.stubGlobal('fetch',fetcher)
  render(<DownloadSourceSettings/> )
  const mirror=await screen.findByRole('radio',{name:/国内镜像源/})
  await waitFor(()=>expect(mirror).toBeEnabled())
  expect(mirror).toBeChecked()
  expect(screen.getByRole('button',{name:'保存下载源'})).toBeDisabled()
  fireEvent.click(screen.getByRole('radio',{name:/^官方源/}))
  expect(fetcher).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button',{name:'保存下载源'}))
  await waitFor(()=>expect(fetcher).toHaveBeenCalledWith('/api/settings/download-source',expect.objectContaining({method:'PUT',body:'{"mode":"official"}'})))
  expect(await screen.findByText('下载源已保存，后续下载安装将使用此设置。')).toBeVisible()
  expect(screen.getByRole('button',{name:'保存下载源'})).toBeDisabled()
})

it('retains a failed save for retry and shows the actual error',async()=>{
  let fail=true
  const fetcher=vi.fn(async(_path:string,init?:RequestInit)=>init?.method==='PUT'&&fail?response({error:'模拟保存失败'},500):response({mode:'mirror'}))
  vi.stubGlobal('fetch',fetcher)
  render(<DownloadSourceSettings/> )
  await waitFor(()=>expect(screen.getByRole('radio',{name:/国内镜像源/})).toBeEnabled())
  fireEvent.click(screen.getByRole('radio',{name:/^官方源/}))
  fireEvent.click(screen.getByRole('button',{name:'保存下载源'}))
  expect(await screen.findByRole('alert')).toHaveTextContent('模拟保存失败')
  expect(screen.getByRole('radio',{name:/^官方源/})).toBeChecked()
  fail=false
  fireEvent.click(screen.getByRole('button',{name:'保存下载源'}))
  expect(await screen.findByText('下载源已保存，后续下载安装将使用此设置。')).toBeVisible()
})
