import {render,screen} from '@testing-library/react'
import {expect,it} from 'vitest'
import {compactDetails,IntelDetailsView} from './IntelDetails'
import {intelMetadataText} from './intelPresentation'
import type {AppSurface} from './types'

const pattern=String.raw`(?<=https://)(trusted\.test)(?=/)`
const surface:AppSurface={kind:'filter_rule',state:'declared',package:'test.app',filter:{mode:'allowlist',pattern,engine:'Java Pattern',match_mode:'search',decode_order:['percent decode','URI parse'],evaluation_order:'denylist first',on_miss:'deny'},inputs:['page origin'],outputs:['bridge eligibility']}
it('preserves App surface-only details when saving an existing record',()=>{
 expect(compactDetails({app_surface:surface})).toEqual({app_surface:surface})
})
it('shows raw regex, engine, order and observed boundaries',()=>{
 render(<IntelDetailsView details={{app_surface:surface}}/>)
 expect(screen.getByText(pattern)).toBeInTheDocument()
 expect(screen.getByText('Java Pattern')).toBeInTheDocument()
 expect(screen.getByText('percent decode → URI parse')).toBeInTheDocument()
 expect(screen.getByText('denylist first')).toBeInTheDocument()
 expect(screen.getByText('静态声明')).toBeInTheDocument()
})
it('searches literal regex syntax and API metadata without JSON escaping',()=>{
 const text=intelMetadataText({app_surface:surface})
 expect(text).toContain(pattern)
 expect(text).toContain('bridge eligibility')
})
