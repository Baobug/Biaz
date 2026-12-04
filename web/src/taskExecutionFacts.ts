import type {Sample,Task} from './types'

export type TaskAppIdentity=NonNullable<Task['sample_identities']>[number]
export const testDirection:Record<string,string>={reverse:'客户端',backend:'服务端',both:'客户端 + 服务端'}
export function taskApps(task:Task,sample?:Sample,identities=task.sample_identities||[]):TaskAppIdentity[]{
 return identities.filter(f=>!f.error&&!!f.package&&(!sample||f.sample_id!==sample.id||!sample.sha256||sample.sha256===f.sha256))
}
export function appDisplayName(app:TaskAppIdentity,sample?:Sample){
 if(app.app_name?.trim()&&!/^[@?]/.test(app.app_name))return app.app_name
 if(sample?.source==='wandoujia'&&sample.id===app.sample_id&&sample.sha256===app.sha256&&sample.package_name===app.package&&!/\.apk$/i.test(sample.name))return sample.name
 return '名称未识别'
}
