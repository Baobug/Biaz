import {render,screen} from '@testing-library/react'
import {expect,it} from 'vitest'
import TaskGuardControl from './TaskGuardControl'

it('shows the server policy version while keeping device and workspace boundaries explicit',()=>{
 const view=render(<TaskGuardControl enabled policy={{revision:2,source:'user'}}/> )
 expect(screen.getByText('服务端策略 v2')).toBeVisible()
 expect(screen.getByText(/本机产出与设备准备保留独立校验/)).toBeVisible()
 view.rerender(<TaskGuardControl enabled={false} policy={{revision:2,source:'user'}}/> )
 expect(screen.queryByText('服务端策略 v2')).not.toBeInTheDocument()
 expect(screen.getByText(/任务归属、设备、路径和联网检查继续生效/)).toBeVisible()
})
