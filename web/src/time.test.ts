import {describe,it,expect} from 'vitest'
import {beijingTime} from './time'
describe('Beijing display time',()=>{
 it('converts UTC and US-offset timestamps to the same Beijing time',()=>{expect(beijingTime('2026-10-26T06:06:00Z')).toBe(beijingTime('2026-10-25T23:06:00-07:00'));expect(beijingTime('2026-10-26T06:06:00Z','time')).toBe('14:06:00')})
 it('uses the Beijing calendar day and handles missing timestamps',()=>{expect(beijingTime('2026-10-25T18:00:00Z','date')).toBe('2026/10/26');expect(beijingTime('invalid')).toBe('—');expect(beijingTime(undefined)).toBe('—')})
})
