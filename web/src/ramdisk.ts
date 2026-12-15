// What the slots' RAM disks cost in memory (see internal/pool/ramdisk.go).

const GB = 1024 ** 3

export interface RAMDiskCost {
  /** Memory every slot's RAM disk may hold (bytes). */
  need: number
  /** Most the server accepts: three quarters of the memory left after the reserve (bytes, 0 when unknown). */
  limit: number
  /** The server refuses these settings. */
  over: boolean
}

// ramDiskCost mirrors the server's check (validateRAMDisk): the reserve is
// capped at half the host's memory.
export function ramDiskCost(slots: number, gb: number, memTotal: number, reserveMb: number): RAMDiskCost {
  const need = Math.max(0, slots) * Math.max(0, gb) * GB
  if (memTotal <= 0) return { need, limit: 0, over: need > 0 }
  const reserve = Math.min(Math.max(0, reserveMb) * 1024 ** 2, memTotal / 2)
  const limit = Math.floor(Math.floor(memTotal - reserve) / 4) * 3
  return { need, limit, over: need > limit }
}

export function gb(bytes: number): string {
  return (bytes / GB).toFixed(1) + ' GB'
}
