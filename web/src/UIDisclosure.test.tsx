import {fireEvent,render,screen} from '@testing-library/react'
import {expect,it,vi} from 'vitest'
import {ExpandableText,MoreActions,UIDisclosure} from './UIDisclosure'

it('preserves unsaved fields when folded and opens invalid fields before validation focus',()=>{
 render(<form><UIDisclosure title="高级配置"><label>保留的草稿<input required defaultValue="原始草稿"/></label></UIDisclosure><button type="submit">保存</button></form>)
 const section=screen.getByText('高级配置').closest('details')!
 expect(section).not.toHaveAttribute('open');fireEvent.click(screen.getByText('高级配置'))
 fireEvent.change(screen.getByLabelText('保留的草稿'),{target:{value:'尚未保存的编辑'}});fireEvent.click(screen.getByText('高级配置'));fireEvent.click(screen.getByText('高级配置'))
 expect(screen.getByLabelText('保留的草稿')).toHaveValue('尚未保存的编辑')
 fireEvent.click(screen.getByText('高级配置'));fireEvent.invalid(screen.getByLabelText('保留的草稿'));expect(section).toHaveAttribute('open')
})
it('opens actionable errors while leaving normal technical details folded',()=>{
 const view=render(<UIDisclosure title="工具详情"><p>原文</p></UIDisclosure>);expect(screen.getByText('工具详情').closest('details')).not.toHaveAttribute('open')
 view.rerender(<UIDisclosure title="工具详情" attention><p>实际错误</p></UIDisclosure>);expect(screen.getByText('工具详情').closest('details')).toHaveAttribute('open');expect(screen.getByText('实际错误')).toBeVisible()
})
it('reveals secondary actions without submitting and supports escape with focus restoration',()=>{
 const action=vi.fn();render(<MoreActions label="更多操作 · 合成项目"><button onClick={action}>维护项目</button></MoreActions>)
 const trigger=screen.getByRole('button',{name:'更多操作 · 合成项目'});expect(screen.queryByRole('button',{name:'维护项目'})).not.toBeInTheDocument()
 fireEvent.click(trigger);expect(action).not.toHaveBeenCalled();expect(trigger).toHaveAttribute('aria-expanded','true')
 fireEvent.keyDown(document,{key:'Escape'});expect(trigger).toHaveAttribute('aria-expanded','false');expect(trigger).toHaveFocus()
 fireEvent.click(trigger);fireEvent.click(screen.getByRole('button',{name:'维护项目'}));expect(action).toHaveBeenCalledOnce();expect(trigger).toHaveAttribute('aria-expanded','false')
})
it('keeps complete raw text available without masking its content',()=>{
 const raw='原文 Cookie=RAW-LOCAL-COOKIE; '+'细节'.repeat(160)
 render(<ExpandableText value={raw} limit={20}/>);expect(screen.getByText(raw)).not.toBeVisible();fireEvent.click(screen.getByText('查看完整内容'));expect(screen.getByText(raw)).toBeVisible()
})
