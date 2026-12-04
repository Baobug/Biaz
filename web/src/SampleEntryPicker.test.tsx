import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import SampleEntryPicker from './SampleEntryPicker'

const samples = [
  { id: 'apk-1', name: 'alpha.apk', platform: 'android', size: 2048, sha256: 'a', package_name: 'com.example.alpha', version_name: '1.0', source: 'runtime_capture', created_at: '2026-10-21T00:00:00Z' },
  { id: 'apk-2', name: 'beta.apk', platform: 'android', size: 10, sha256: 'b', created_at: '2026-10-21T00:00:00Z' }
]

describe('sample entry picker', () => {
  it('uses Enter in search to choose an APK without submitting the task',()=>{
    const submit=vi.fn(event=>event.preventDefault()),onChange=vi.fn()
    render(<form onSubmit={submit}><SampleEntryPicker samples={samples} value="" onChange={onChange} label="测试样本"/></form>)
    fireEvent.click(screen.getByRole('button',{name:'从样本库选择 APK'}))
    fireEvent.change(screen.getByLabelText('搜索样本'),{target:{value:'beta'}})
    fireEvent.keyDown(screen.getByLabelText('搜索样本'),{key:'Enter'})
    expect(onChange).toHaveBeenCalledWith('sample:apk-2')
    expect(submit).not.toHaveBeenCalled()
  })
  it('excludes non-APK resources and searches package versions and hashes',()=>{
    render(<SampleEntryPicker samples={[...samples,{...samples[0],id:'ios',name:'ios.ipa',platform:'ios'},{...samples[0],id:'image',name:'firmware.img',platform:'firmware'},{...samples[0],id:'binary',name:'archive.zip'}]} value="" onChange={vi.fn()} label="测试样本"/>)
    fireEvent.click(screen.getByRole('button',{name:'从样本库选择 APK'}))
    expect(screen.getAllByRole('option')).toHaveLength(2)
    fireEvent.change(screen.getByLabelText('搜索样本'),{target:{value:'1.0'}})
    expect(screen.getAllByRole('option')).toHaveLength(1)
    expect(screen.getByRole('option',{name:/alpha\.apk/})).toBeInTheDocument()
  })

  it('supports arrow keys and Escape without closing the enclosing dialog',()=>{
    const outer=vi.fn()
    render(<div onKeyDown={outer}><SampleEntryPicker samples={samples} value="" onChange={vi.fn()} label="测试样本"/></div>)
    const trigger=screen.getByRole('button',{name:'从样本库选择 APK'})
    fireEvent.click(trigger)
    const input=screen.getByLabelText('搜索样本')
    expect(input).toHaveFocus()
    fireEvent.keyDown(input,{key:'ArrowDown'})
    expect(screen.getAllByRole('option')[0]).toHaveFocus()
    fireEvent.keyDown(document.activeElement!,{key:'ArrowDown'})
    expect(screen.getAllByRole('option')[1]).toHaveFocus()
    fireEvent.keyDown(document.activeElement!,{key:'Home'})
    expect(screen.getAllByRole('option')[0]).toHaveFocus()
    outer.mockClear()
    fireEvent.keyDown(document.activeElement!,{key:'Escape'})
    expect(outer).not.toHaveBeenCalled()
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(trigger).toHaveFocus()
  })
  it('opens the library, filters and selects a sample', () => {
    const onChange = vi.fn()
    render(<SampleEntryPicker samples={samples} value="" onChange={onChange} label="测试样本"/>)
    expect(screen.getByText('必选')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '从样本库选择 APK' }))
    expect(screen.getByRole('listbox', { name: '测试样本列表' })).toBeInTheDocument()
    expect(screen.getAllByRole('option')).toHaveLength(2)
    fireEvent.change(screen.getByLabelText('搜索样本'), { target: { value: 'alpha' } })
    expect(screen.getAllByRole('option')).toHaveLength(1)
    fireEvent.click(screen.getByRole('option', { name: /alpha\.apk/ }))
    expect(onChange).toHaveBeenCalledWith('sample:apk-1')
    expect(screen.queryByRole('listbox', { name: '测试样本列表' })).not.toBeInTheDocument()
  })

  it('shows a hint when the library has no matching samples', () => {
    render(<SampleEntryPicker samples={[]} value="" onChange={vi.fn()} label="测试样本"/>)
    fireEvent.click(screen.getByRole('button', { name: '从样本库选择 APK' }))
    expect(screen.getByText('暂无可选 Android APK')).toBeInTheDocument()
  })

  it('renders the selected chip, reopens the list and clears the choice', () => {
    const onChange = vi.fn()
    const view = render(<SampleEntryPicker samples={samples} value="sample:apk-1" onChange={onChange} label="测试样本"/>)
    expect(screen.getByText('alpha.apk')).toBeInTheDocument()
    expect(screen.getByText(/com\.example\.alpha/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '更换' }))
    expect(screen.getByRole('listbox', { name: '测试样本列表' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '清除测试样本' }))
    expect(onChange).toHaveBeenCalledWith('')
    view.rerender(<SampleEntryPicker samples={samples} value="" onChange={onChange} label="测试样本"/>)
    expect(screen.queryByText('alpha.apk')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '从样本库选择 APK' })).toBeInTheDocument()
  })
})
