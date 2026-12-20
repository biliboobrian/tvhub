import { reactive } from 'vue'

async function request(method, url, body) {
  const res = await fetch(url, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.status === 204) return null
  const data = await res.json().catch(() => null)
  if (!res.ok) throw new Error(data?.error || `Erreur HTTP ${res.status}`)
  return data
}

export const api = {
  get: (url) => request('GET', url),
  post: (url, body = {}) => request('POST', url, body),
  put: (url, body = {}) => request('PUT', url, body),
  del: (url) => request('DELETE', url),
}

// Shared UI state: server info, toasts and the video player.
export const ui = reactive({
  info: { playlist_url: '', token_query: '', default_lang: '' },
  toasts: [],
  player: null, // { title, url }
  activity: [], // background tasks running on the server
  activityEnded: 0, // bumped each time a background task ends
})

// Forum account used by the Scraper tab. Kept in memory only: it survives
// a change of tab, not a reload of the page.
export const forumLogin = reactive({ open: false, username: '', password: '' })

let toastId = 0
export function notify(message, type = 'ok') {
  const id = ++toastId
  ui.toasts.push({ id, message, type })
  setTimeout(() => {
    const i = ui.toasts.findIndex((t) => t.id === id)
    if (i >= 0) ui.toasts.splice(i, 1)
  }, type === 'error' ? 7000 : 3500)
}

/** Runs an async action and reports its failure as a toast. */
export async function attempt(fn) {
  try {
    return await fn()
  } catch (e) {
    notify(e.message, 'error')
    return undefined
  }
}

export function play(title, url) {
  ui.player = { title, url }
}

export const channelStreamUrl = (id) => `/stream/${id}.ts${ui.info.token_query}`
