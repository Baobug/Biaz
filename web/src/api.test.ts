import {expect,it,vi} from 'vitest'
import {api} from './api'
it('distinguishes an unavailable Baiz backend from provider authentication errors',async()=>{
 vi.stubGlobal('fetch',vi.fn(async()=>{throw new TypeError('Failed to fetch')}))
 await expect(api('/api/runtime/providers/models',{})).rejects.toMatchObject({status:0,message:expect.stringContaining('无法连接 Baiz 后端')})
})
