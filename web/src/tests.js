// Presentation of stream test results, shared by the views.
export const VERDICTS = {
  good: { label: 'Bon', css: 'ok' },
  fair: { label: 'Moyen', css: 'warn' },
  poor: { label: 'Mauvais', css: 'bad' },
  dead: { label: 'Hors service', css: 'bad' },
}

export const mbps = (kbps) => (kbps / 1000).toFixed(1).replace('.', ',')

export function quality(t) {
  if (!t.height) return t.audio_codec ? `Audio ${t.audio_codec}` : '—'
  const h = t.height
  const label = h >= 2000 ? '4K' : h >= 1400 ? '1440p' : h >= 1000 ? 'Full HD' : h >= 700 ? 'HD' : 'SD'
  return `${label} · ${t.width}×${h}`
}

export const codecs = (t) => [t.video_codec, t.fps ? `${Math.round(t.fps)} i/s` : '', t.audio_codec].filter(Boolean).join(' · ')

export const when = (ts) => new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })

/** One-line summary of a result. */
export function summary(t) {
  if (!t.ok) return t.error
  return [quality(t), `${mbps(t.bitrate_kbps)} Mb/s`, t.stable ? 'stable' : 'instable'].join(' · ')
}

/**
 * Stability of the sources a channel can play, from their last test.
 * level: 'ok' (all stable), 'warn' (some), 'bad' (none), '' (nothing tested).
 */
export function stability(sources) {
  const st = { level: '', label: 'Non testé', stable: 0, unstable: 0, dead: 0, untested: 0, stalls: 0, cuts: 0, first: '', last: 0 }
  const active = sources.filter((s) => s.enabled && !s.mismatch)
  active.forEach((s, i) => {
    const t = s.test
    const kind = !t ? 'untested' : !t.ok ? 'dead' : t.stable ? 'stable' : 'unstable'
    st[kind]++
    if (i === 0) st.first = kind
    if (!t) return
    st.stalls += t.stalls || 0
    if (t.cut) st.cuts++
    st.last = Math.max(st.last, s.tested_at || 0)
  })
  const tested = st.stable + st.unstable + st.dead
  if (!tested) return st
  if (st.stable === tested) Object.assign(st, { level: 'ok', label: 'Stable' })
  else if (st.stable) Object.assign(st, { level: 'warn', label: 'Partielle' })
  else Object.assign(st, { level: 'bad', label: 'Instable' })
  return st
}

/** "3 stables · 1 instable · 2 non testés" */
export function stabilityDetail(st) {
  const n = (count, one, many) => (count ? `${count} ${count > 1 ? many : one}` : '')
  return [
    n(st.stable, 'stable', 'stables'),
    n(st.unstable, 'instable', 'instables'),
    n(st.dead, 'hors service', 'hors service'),
    n(st.untested, 'non testé', 'non testés'),
  ].filter(Boolean).join(' · ')
}

export const QUALITIES = ['SD', 'HD', 'FHD', 'QHD', '4K', 'Audio']
export const CODECS = ['h264', 'hevc', 'mpeg2', 'av1', 'vp9', 'aac', 'mp3']

/** "FHD · H264", or '' when the channel is not locked yet. */
export const profileLabel = (c) => (c.quality ? `${c.quality} · ${(c.codec || '').toUpperCase()}` : '')
