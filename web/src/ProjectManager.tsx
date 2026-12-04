import './resource-index.css'
import {beijingTime} from './time'
import {ExpandableText} from './UIDisclosure'
import DevicePicker from './DevicePicker'
import TaskCapturePicker from './TaskCapturePicker'
import FormDialog from './FormDialog'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from './api'
import { Icon } from './Icon'
import type { Project } from './types'
import { ActionButton, ConfirmDeviceDialog, IntegrationEmpty, IntegrationError, IntegrationHeading } from './IntegrationUI'

function ProjectEditor({ project, onClose, onSaved }: { project: Project; onClose: () => void; onSaved: () => Promise<void> }) {
  const [name, setName] = useState(project.name), [description, setDescription] = useState(project.description), [scope, setScope] = useState(project.scope.join('\n'))
  const [deviceSerial, setDeviceSerial] = useState(project.device_serial || '')
  const [error, setError] = useState(''), [busy, setBusy] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const close = useRef(onClose); close.current = ()=>{if(!busy)onClose()}
  useEffect(() => { const before = document.activeElement as HTMLElement; const overflow = document.body.style.overflow; document.body.style.overflow = 'hidden'; ref.current?.querySelector('input')?.focus(); const key = (event: KeyboardEvent) => { if (event.key === 'Escape') close.current(); if (event.key === 'Tab') { const elements = ref.current?.querySelectorAll<HTMLElement>('button:not(:disabled),input,textarea,select'); if (!elements?.length) return; if (event.shiftKey && document.activeElement === elements[0]) { event.preventDefault(); elements[elements.length - 1].focus() } else if (!event.shiftKey && document.activeElement === elements[elements.length - 1]) { event.preventDefault(); elements[0].focus() } } }; document.addEventListener('keydown', key); return () => { document.body.style.overflow = overflow; document.removeEventListener('keydown', key); before?.focus() } }, [])
  async function save(event: FormEvent) {
	    event.preventDefault();if(!deviceSerial){setError('请选择项目执行设备或模拟器');return}; setBusy(true); setError('')
    try { await api(`/api/projects/${project.id}`, { name: name.trim(), description, scope: scope.split(/[\n,，]/).map(v => v.trim()).filter(Boolean), device_serial: deviceSerial }, 'PUT'); await onSaved(); onClose() }
    catch (reason) { setError(reason instanceof Error ? reason.message : '保存失败') }
    finally { setBusy(false) }
  }
  return <div className="modal-backdrop"><div className="modal" ref={ref} role="dialog" aria-modal="true" aria-labelledby="project-editor-title"><div className="modal-header"><div><h2 id="project-editor-title">编辑项目</h2><p>修改项目资料、目标范围和执行设备。</p></div><button className="icon-button" aria-label="关闭编辑项目" disabled={busy} onClick={onClose}><Icon name="close"/></button></div><form onSubmit={event => void save(event)}><div className="modal-fields"><label>项目名称<input required maxLength={60} value={name} onChange={event => setName(event.target.value)}/></label><label>项目说明<textarea rows={3} value={description} maxLength={4000} onChange={event => setDescription(event.target.value)}/></label><label>授权范围（可选）<textarea rows={4} value={scope} onChange={event => setScope(event.target.value)} placeholder="留空表示当前项目全部目标"/><span className="field-hint">留空：全部授权，项目内不额外限制 HTTP(S) 目标；填写后按协议、域名、端口与路径校验。</span></label><DevicePicker value={deviceSerial} onChange={setDeviceSerial} label="项目执行设备 / 模拟器"/>{error && <IntegrationError>{error}</IntegrationError>}</div><div className="modal-footer"><ActionButton type="button" disabled={busy} onClick={onClose}>取消</ActionButton><ActionButton type="submit" className="primary" disabled={busy}>{busy ? '保存中…' : '保存项目'}</ActionButton></div></form></div></div>
}

export default function ProjectManager({ projects, currentProjectId, onSelect, onCreate, onCreateTask, onChanged, onDeleted }: { projects: Project[]; currentProjectId: string; onSelect: (id: string) => void; onCreate: () => void; onCreateTask: (projectId: string) => void; onChanged: () => Promise<void>; onDeleted: (id: string) => void }) {
  const [resourceProject,setResourceProject]=useState<Project>()
  const [query, setQuery] = useState(''), [edit, setEdit] = useState<Project>(), [confirm, setConfirm] = useState<Project>(), [busy, setBusy] = useState(false), [error, setError] = useState('')
  async function remove() {
    if (!confirm) return
    setBusy(true); setError('')
    try { await api(`/api/projects/${confirm.id}`, {}, 'DELETE'); onDeleted(confirm.id); setConfirm(undefined); await onChanged() }
    catch (reason) { setError(reason instanceof Error ? reason.message : '删除失败'); setConfirm(undefined) }
    finally { setBusy(false) }
  }
  const visible = projects.filter(project => `${project.name} ${project.description}`.toLowerCase().includes(query.toLowerCase()))
  return <>
    <section className="project-register" aria-label="项目目录">
      <IntegrationHeading eyebrow="PROJECT WORKSPACES" title="项目管理" description="按项目查看授权范围、执行设备和关联任务。" action={<ActionButton className="primary" icon="plus" onClick={onCreate}>创建项目</ActionButton>}/>
      {error && <IntegrationError>{error}</IntegrationError>}
      <div className="register-toolbar">
        <div className="search-input"><Icon name="search" size={17}/><input aria-label="搜索项目" value={query} onChange={event => setQuery(event.target.value)} placeholder="搜索项目名称或说明"/></div>
        <span>{query ? `${visible.length} / ${projects.length}` : projects.length} 个项目</span>
      </div>
      {visible.length ? <div className="register-entries">
        {visible.map(project => <article className="register-row" key={project.id} aria-label={project.name}>
          <div className="register-identity">
            <div className="register-date"><time dateTime={project.created_at}>{beijingTime(project.created_at,'date')}</time> 建立</div>
            <h2>{project.name}</h2>
            {project.description && <ExpandableText value={project.description} label="完整项目说明"/>}
            {currentProjectId === project.id && <span className="register-current"><Icon name="check" size={13}/>当前工作空间</span>}
          </div>
          <dl className="register-facts">
            <div><dt>目标范围</dt><dd>{project.scope.length
              ? <ul className="register-scopes">{project.scope.map(scope => <li key={scope}><code>{scope}</code></li>)}</ul>
              : '全部授权 · 项目内不额外限制目标'}</dd></div>
            <div><dt>执行设备</dt><dd><code>{project.device_serial || '尚未选择'}</code></dd></div>
          </dl>
          <div className="register-actions">
            <ActionButton className="register-enter" onClick={() => onSelect(project.id)}>进入项目<Icon name="arrow" size={15}/></ActionButton>
            <ActionButton disabled={busy} onClick={() => onCreateTask(project.id)}>创建任务</ActionButton>
              <ActionButton disabled={busy || !project.device_serial} onClick={() => setResourceProject(project)}>资源采集</ActionButton>
              <ActionButton disabled={busy} onClick={() => setEdit(project)}>编辑</ActionButton>
              <ActionButton className="danger-button" disabled={busy} onClick={() => setConfirm(project)}>删除</ActionButton>
          </div>
        </article>)}
      </div> : <div className="register-empty"><IntegrationEmpty icon="folder" title={projects.length ? '没有匹配的项目' : '创建第一个项目工作空间'}>
        {projects.length ? '可以按项目名称或说明搜索。' : '创建项目时可指定授权范围与执行设备。'}
      </IntegrationEmpty></div>}
    </section>
    {edit && <ProjectEditor project={edit} onClose={() => setEdit(undefined)} onSaved={onChanged}/>}
    {resourceProject&&<FormDialog title={`${resourceProject.name} · 资源采集`} description="可选操作；采集物保留项目来源，样本在全局样本库共享。" onClose={()=>setResourceProject(undefined)}><div className="modal-fields"><div className="project-device-summary"><Icon name="phone" size={18}/><span>项目设备</span><code>{resourceProject.device_serial}</code></div><TaskCapturePicker projectId={resourceProject.id} serial={resourceProject.device_serial||''}/></div></FormDialog>}
    {confirm && <ConfirmDeviceDialog title={`删除项目“${confirm.name}”？`} label="删除项目与记录" busy={busy} onCancel={() => setConfirm(undefined)} onConfirm={() => void remove()}><p>将删除该项目的任务、报告与情报；全局样本、知识、下载记录、采集资料及已生成的工作目录文件保留。执行、排队、下载或设备操作仍在进行时，服务端会阻止删除。</p></ConfirmDeviceDialog>}
  </>
}
