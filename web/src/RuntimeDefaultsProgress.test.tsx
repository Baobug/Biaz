import {render,screen,within} from '@testing-library/react'
import {it,expect,vi} from 'vitest'
import RuntimeDefaults from './RuntimeDefaults'
import type {DefaultsStatus} from './RuntimeSettings'
const missing={kind:'skills',id:'needed',name:'缺失的技能',installed:false,status:'missing'}
const status:DefaultsStatus={version:22,jadx_cli_ready:false,toolchain:{tools:[{id:'frida',name:'Frida',available:false}]},items:[missing],warnings:[]}
it('shows actual detection stages and names missing defaults and host tools',()=>{
 render(<RuntimeDefaults status={status} busy onDetect={vi.fn()} onEdit={vi.fn()} progress={[{phase:'checked',message:'已检测到缺失项',completed:0,total:1,missing:[missing],missing_tools:status.toolchain.tools}]}/>)
 expect(screen.getByRole('status')).toHaveTextContent('已检测到缺失项')
 expect(screen.getByRole('progressbar',{name:'默认项处理进度'})).toHaveAttribute('value','0')
 const list=within(screen.getByRole('region',{name:'缺失项清单'}));expect(list.getByText('缺失的技能')).toBeInTheDocument();expect(list.getByText('Frida')).toBeInTheDocument();expect(list.getByText(/待补齐/)).toBeInTheDocument()
})
