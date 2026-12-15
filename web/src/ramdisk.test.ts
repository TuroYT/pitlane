import { describe, expect, it } from 'vitest'
import { gb, ramDiskCost } from './ramdisk'

const prod = 24000 * 1024 ** 2 // pitlane.lan

describe('ramDiskCost', () => {
  it('is free when off', () => {
    expect(ramDiskCost(11, 0, prod, 2048)).toEqual({ need: 0, limit: expect.any(Number), over: false })
  })
  it('matches the server limit at its edges', () => {
    expect(ramDiskCost(16, 1, prod, 2048).over).toBe(false)
    expect(ramDiskCost(17, 1, prod, 2048).over).toBe(true)
    expect(gb(ramDiskCost(17, 1, prod, 2048).limit)).toBe('16.1 GB')
    expect(ramDiskCost(3, 4, 16 * 1024 ** 3, 0).over).toBe(false) // exactly at the limit
  })
  it('caps the reserve at half the memory', () => {
    expect(ramDiskCost(1, 3, 8 * 1024 ** 3, 1 << 20).over).toBe(false)
  })
  it('refuses when the memory is unknown', () => {
    expect(ramDiskCost(1, 1, 0, 2048).over).toBe(true)
    expect(ramDiskCost(1, 0, 0, 2048).over).toBe(false)
  })
})
