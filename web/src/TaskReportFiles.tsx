import type {Task} from './types'
import {Icon} from './Icon'
export function finalReportFiles(task:Task){
 const ids=task.report_generation?.file_ids
 return (task.report_files||[]).filter(report=>report.kind==='final'&&report.status==='published'&&!report.partial&&(!ids?.length||ids.includes(report.id)))
}
export function ReportDownloadLinks({task}:{task:Task}){
 return <>{finalReportFiles(task).map(report=><a key={report.id} className="button" href={`/api/tasks/${encodeURIComponent(task.id)}/report-files/${encodeURIComponent(report.id)}?download=1`} download><Icon name="download" size={16}/>{report.format==='docx'?'下载 Word 报告':'下载 Markdown 报告'}</a>)}</>
}
export default function TaskReportFiles({task}:{task:Task}){
 const reports=finalReportFiles(task)
 if(!reports.length)return null
 return <section aria-label="成品报告文件" className="report-final-files"><div className="button-group"><ReportDownloadLinks task={task}/></div></section>
}
