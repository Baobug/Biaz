import {render,screen} from '@testing-library/react'
import {describe,it,expect} from 'vitest'
import TaskReportFiles from './TaskReportFiles'
import type {Task} from './types'
const report={id:'report-one',module:'reverse',run_id:'run',title:'完整客户端报告',kind:'analysis',path:'artifacts/report-files/one.md',source_path:'artifacts/reports/reverse/run/report.md',sha256:'a'.repeat(64),bytes:24000,status:'agent_authored' as const,created_at:''}
describe('complete task report files',()=>{
 it('does not add a panel to legacy tasks',()=>{const {container}=render(<TaskReportFiles task={{id:'t'} as Task}/>);expect(container).toBeEmptyDOMElement()})
 it('does not expose historical analysis as a finished report',()=>{const {container}=render(<TaskReportFiles task={{id:'own-task',report_files:[report]} as Task}/>);expect(container).toBeEmptyDOMElement()})
 it('does not present a partial export as a final report',()=>{const {container}=render(<TaskReportFiles task={{id:'t',report_files:[{...report,kind:'final',status:'published',partial:true}]} as Task}/>);expect(container).toBeEmptyDOMElement()})
 it('shows final formats without historical material',()=>{render(<TaskReportFiles task={{id:'t',report_files:[report,{...report,id:'final-md',kind:'final',format:'markdown',path:'result/final.md',status:'published'},{...report,id:'final-word',kind:'final',format:'docx',path:'result/final.docx',status:'published'}]} as Task}/>);expect(screen.getByRole('link',{name:'下载 Word 报告'})).toHaveAttribute('href','/api/tasks/t/report-files/final-word?download=1');expect(screen.getByRole('link',{name:'下载 Markdown 报告'})).toBeInTheDocument();expect(screen.queryByText(/历史分析材料/)).not.toBeInTheDocument();expect(screen.queryByText('完整客户端报告')).not.toBeInTheDocument()})
})
