<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, attempt, forumLogin, notify } from '../api.js'

// Reads a web page and lists the M3U playlists and Stalker portals it
// gives; the ones ticked are then added like any other playlist. The list
// and the import live on the server: leaving this tab, or the browser,
// does not stop the import, and coming back shows where it is.
const route = useRoute()
const router = useRouter()

const input = ref(typeof route.query.url === 'string' ? route.query.url : '')
const scanning = ref(false)
const starting = ref(false)
const session = ref({ source: '', scanned: false, rows: [], files: 0, denied: 0, running: false, done: 0, total: 0, banned: [] })
const selected = reactive(new Set())
const opts = reactive({ only_known: false, refresh_hours: 0, test: false, parallel: 3, seconds: 10 })
let timer = null

// Pages the server reads again by itself, once a day, with the pages that
// follow them in their thread.
const watching = ref({ watches: [], running: 0, pages: 0, tried: 0, added: 0, hours: 24 })
const savingWatch = ref(false)
let watchTimer = null

const rows = computed(() => session.value.rows)
const running = computed(() => session.value.running)
const busy = computed(() => scanning.value || starting.value || running.value)
const files = computed(() => ({ read: session.value.files, denied: session.value.denied }))

/** A single address is a page to read; anything else is the text of a page. */
const pageUrl = computed(() => {
  const v = input.value.trim()
  return /^https?:\/\/\S+$/i.test(v) ? v : ''
})

const m3u = computed(() => rows.value.filter((r) => r.kind === 'm3u'))
const portals = computed(() => rows.value.filter((r) => r.kind === 'stalker'))
const addable = (r) => !r.known && r.state !== 'done'
const picked = computed(() => rows.value.filter((r) => selected.has(r.key) && addable(r)))
const count = (state) => rows.value.filter((r) => r.state === state).length

const watch = computed(() => watching.value.watches.find((w) => w.url === pageUrl.value))

/** Follows the check of a watched page while it runs. */
function followWatch() {
  clearTimeout(watchTimer)
  if (!watching.value.running) return
  watchTimer = setTimeout(async () => {
    try {
      watching.value = await api.get('/api/scrape/watches')
    } catch {
      /* transient */
    }
    followWatch()
  }, 2000)
}

function showWatches(state) {
  if (!state) return
  watching.value = state
  followWatch()
}

/** Starts or stops watching the page whose address is typed in. */
async function toggleWatch(event) {
  if (!pageUrl.value || savingWatch.value) return
  savingWatch.value = true
  if (event.target.checked) {
    const body = { url: pageUrl.value, only_known: opts.only_known, refresh_hours: Number(opts.refresh_hours) || 0 }
    if (opts.test) body.test = { parallel: Number(opts.parallel) || 3, seconds: Number(opts.seconds) || 10 }
    if (forumLogin.open && forumLogin.username) body.login = { username: forumLogin.username, password: forumLogin.password }
    const res = await attempt(() => api.post('/api/scrape/watches', body))
    if (res) notify(`Page surveillée : relue toutes les ${res.hours} h avec les pages suivantes`)
    showWatches(res)
  } else if (watch.value) {
    showWatches(await attempt(() => api.del(`/api/scrape/watches/${watch.value.id}`)))
  }
  savingWatch.value = false
  event.target.checked = !!watch.value
}

async function unwatch(w) {
  if (!confirm(`Ne plus surveiller ${w.url} ?`)) return
  showWatches(await attempt(() => api.del(`/api/scrape/watches/${w.id}`)))
}

async function checkNow(w) {
  showWatches(await attempt(() => api.post(`/api/scrape/watches/${w.id}/check`)))
}

const when = (ts) => new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })

function watchOptions(w) {
  return [
    w.username ? `compte « ${w.username} »` : 'sans compte',
    w.only_known ? 'chaînes existantes seulement' : 'tous les flux',
    w.refresh_hours ? `rafraîchi toutes les ${w.refresh_hours} h` : '',
    w.test_parallel ? `flux testés (${w.test_seconds} s)` : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

/** Follows the import while it runs. */
function follow() {
  clearTimeout(timer)
  if (!running.value) return
  timer = setTimeout(async () => {
    try {
      const was = session.value.running
      session.value = await api.get('/api/scrape')
      if (was && !session.value.running) finished()
    } catch {
      /* transient */
    }
    follow()
  }, 1500)
}

function finished() {
  const streams = rows.value.reduce((n, r) => n + (r.state === 'done' ? r.streams : 0), 0)
  const done = count('done')
  const failed = count('failed')
  const skipped = count('skipped')
  if (done) notify(`${done} source(s) ajoutée(s) : ${streams.toLocaleString('fr-FR')} flux${failed ? ` · ${failed} en échec` : ''}${skipped ? ` · ${skipped} ignorée(s), serveur banni` : ''}`)
  else notify('Aucune source n’a pu être ajoutée : voir le détail dans la liste', 'error')
  for (const r of rows.value) if (!addable(r)) selected.delete(r.key)
}

function show(state, tick) {
  session.value = state
  if (tick) {
    selected.clear()
    for (const r of state.rows) if (addable(r) && (!state.running || r.state === 'queued' || r.state === 'busy')) selected.add(r.key)
  }
  follow()
}

async function scan() {
  if (!input.value.trim() || busy.value) return
  router.replace({ query: pageUrl.value ? { url: pageUrl.value } : {} })
  const body = pageUrl.value ? { url: pageUrl.value } : { text: input.value }
  if (pageUrl.value && forumLogin.open && forumLogin.username) body.login = { username: forumLogin.username, password: forumLogin.password }
  scanning.value = true
  const res = await attempt(() => api.post('/api/scrape', body))
  scanning.value = false
  if (res) show(res, true)
}

function toggle(r) {
  selected.has(r.key) ? selected.delete(r.key) : selected.add(r.key)
}

function toggleAll(list) {
  const open = list.filter(addable)
  const all = open.every((r) => selected.has(r.key))
  for (const r of open) all ? selected.delete(r.key) : selected.add(r.key)
}
const allPicked = (list) => list.some(addable) && list.filter(addable).every((r) => selected.has(r.key))

function host(u) {
  try {
    return new URL(u).host
  } catch {
    return u
  }
}

/** Asks the server to add the ticked playlists and portals, one after the other. */
async function addPicked() {
  if (!picked.value.length || busy.value) return
  const body = { keys: picked.value.map((r) => r.key), only_known: opts.only_known, refresh_hours: Number(opts.refresh_hours) || 0 }
  if (opts.test) body.test = { parallel: Number(opts.parallel) || 3, seconds: Number(opts.seconds) || 10 }
  starting.value = true
  const res = await attempt(() => api.post('/api/scrape/import', body))
  starting.value = false
  if (res) show(res, false)
}

async function cancel() {
  const res = await attempt(() => api.del('/api/scrape/import'))
  if (res) show(res, false)
}

const browse = (r) => router.push({ name: r.kind === 'stalker' ? 'stalker-browse' : 'playlists-browse', params: { id: r.playlist_id } })

onMounted(async () => {
  attempt(() => api.get('/api/scrape/watches')).then(showWatches)
  // What the server last read, and its import if one is running or over.
  const state = await attempt(() => api.get('/api/scrape'))
  if (state?.scanned && (state.running || !pageUrl.value || state.source === pageUrl.value)) {
    show(state, true)
    if (state.source) {
      input.value = state.source
      if (route.query.url !== state.source) router.replace({ query: { url: state.source } })
    }
  } else if (pageUrl.value) {
    scan() // the address names another page: read it
  }
})
onBeforeUnmount(() => {
  clearTimeout(timer)
  clearTimeout(watchTimer)
})
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Scraper</h1>
      <span class="muted">Lit une page web et y relève les playlists M3U et les portails Stalker (URL + adresse MAC) qu’elle donne.</span>
    </div>

    <form class="scrape-form" @submit.prevent="scan">
      <textarea v-model="input" rows="2" placeholder="https://… (adresse de la page) — ou collez ici le texte de la page" aria-label="Adresse de la page, ou son texte" @keydown.enter.exact.prevent="scan"></textarea>
      <button class="btn primary" :disabled="busy || !input.trim()" :title="running ? 'Un import est en cours : attendez sa fin ou arrêtez-le' : ''">{{ scanning ? (forumLogin.open && forumLogin.username && pageUrl ? 'Connexion au forum…' : 'Lecture de la page…') : pageUrl || !input.trim() ? 'Analyser la page' : 'Analyser le texte' }}</button>
    </form>
    <div class="scrape-login">
      <label class="check"><input v-model="forumLogin.open" type="checkbox" /> La page est sur un forum (phpBB ou XenForo) : m’y connecter d’abord</label>
      <template v-if="forumLogin.open">
        <input v-model.trim="forumLogin.username" placeholder="Identifiant du forum" aria-label="Identifiant du forum" autocomplete="username" @keydown.enter.prevent="scan" />
        <input v-model="forumLogin.password" type="password" placeholder="Mot de passe" aria-label="Mot de passe du forum" autocomplete="current-password" @keydown.enter.prevent="scan" />
        <span class="muted small">Envoyés au forum pour lire le contenu réservé aux membres ; tvhub ne les enregistre pas, sauf pour une page surveillée.</span>
      </template>
    </div>
    <div class="scrape-login">
      <label class="check" :title="pageUrl ? '' : 'Indiquez d’abord l’adresse de la page'">
        <input type="checkbox" :checked="!!watch" :disabled="!pageUrl || savingWatch" @change="toggleWatch" />
        Surveiller cette page : la relire une fois par jour, avec les pages suivantes du sujet quand le forum en a, et ajouter d’elle-même les nouvelles sources
      </label>
      <span v-if="pageUrl && !watch" class="muted small">
        Avec les options d’ajout choisies plus bas. Ce qui est listé maintenant reste à ajouter à la main.
        <template v-if="forumLogin.open && forumLogin.username">L’identifiant et le mot de passe du forum seront enregistrés sur le serveur pour ces lectures.</template>
      </span>
    </div>
    <p class="muted small">
      Si la page refuse d’être lue (protection anti-robots) ou ne remplit ses listes qu’avec du JavaScript, ouvrez-la dans votre navigateur, copiez tout son texte et collez-le ici.
    </p>

    <p v-if="session.scanned && (files.read || files.denied)" class="small" :class="files.denied ? 'warn-text' : 'muted'">
      <template v-if="files.read">{{ files.read }} pièce(s) jointe(s) lue(s). </template>
      <template v-if="files.denied">{{ files.denied }} pièce(s) jointe(s) refusée(s) par le forum : elles sont réservées aux membres{{ forumLogin.open && forumLogin.username ? ' ayant les droits nécessaires' : ', connectez-vous ci-dessus pour les lire' }}.</template>
    </p>

    <p v-if="session.scanned && !rows.length" class="empty">Aucune playlist M3U ni portail Stalker trouvé {{ pageUrl ? 'sur cette page' : 'dans ce texte' }}.</p>

    <template v-if="rows.length">
      <div v-if="running" class="selection-bar active">
        <span class="spinner"></span>
        <strong>Import en cours : {{ session.done }} / {{ session.total }}</strong>
        <div class="progress"><span :style="{ width: (session.done / session.total) * 100 + '%' }"></span></div>
        <span class="muted small">{{ count('done') }} ajoutée(s) · {{ count('failed') }} en échec<template v-if="count('skipped')"> · {{ count('skipped') }} ignorée(s)</template>. L’import continue si vous quittez cette page.</span>
        <span class="spacer"></span>
        <button class="btn danger" @click="cancel">Arrêter</button>
      </div>
      <div v-else class="selection-bar" :class="{ active: picked.length }">
        <strong>{{ m3u.length }} M3U · {{ portals.length }} Stalker</strong>
        <span v-if="count('done') || count('failed')" class="muted small">{{ count('done') }} ajoutée(s) · {{ count('failed') }} en échec<template v-if="count('skipped')"> · {{ count('skipped') }} ignorée(s)</template></span>
        <label class="check" title="Un flux est gardé si son nom, débarrassé de la qualité et de la langue, est celui d’une chaîne de l’onglet Chaînes.">
          <input v-model="opts.only_known" type="checkbox" /> chaînes existantes seulement
        </label>
        <label class="check">rafraîchir toutes les <input v-model="opts.refresh_hours" type="number" min="0" class="tiny" /> h</label>
        <label class="check"><input v-model="opts.test" type="checkbox" /> tester les flux</label>
        <template v-if="opts.test">
          <label class="check">en parallèle <input v-model="opts.parallel" type="number" min="1" max="16" class="tiny" /></label>
          <label class="check">secondes par flux <input v-model="opts.seconds" type="number" min="4" max="120" class="tiny" /></label>
        </template>
        <span class="spacer"></span>
        <button class="btn primary" :disabled="busy || !picked.length" @click="addPicked">Ajouter la sélection ({{ picked.length }})</button>
      </div>

      <p v-if="session.banned?.length" class="small warn-text scrape-banned">
        <strong>{{ session.banned.length }} serveur(s) banni(s) pour cet import</strong> (aucune réponse ou erreur ; un simple refus d’identifiant ou d’adresse MAC ne bannit pas) : le reste de ce qu’ils hébergent {{ running ? 'est' : 'a été' }} ignoré.
        <span v-for="b in session.banned" :key="b" class="badge bad">{{ b }}</span>
      </p>

      <template v-for="block in [{ title: 'Playlists M3U', list: m3u }, { title: 'Portails Stalker', list: portals }]" :key="block.title">
        <template v-if="block.list.length">
          <h2 class="scrape-title">{{ block.title }} <span class="count">{{ block.list.length }}</span></h2>
          <table class="table">
            <thead>
              <tr>
                <th class="check"><input type="checkbox" :checked="allPicked(block.list)" :disabled="!block.list.some(addable) || busy" :aria-label="`Tout sélectionner : ${block.title}`" @change="toggleAll(block.list)" /></th>
                <th>Serveur</th>
                <th>Adresse</th>
                <th v-if="block.list === portals">Adresse MAC</th>
                <th>État</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in block.list" :key="r.key" :class="{ selected: selected.has(r.key) && addable(r), off: r.known }">
                <td class="check"><input type="checkbox" :checked="selected.has(r.key) && addable(r)" :disabled="!addable(r) || busy" :aria-label="`Sélectionner ${r.url} ${r.mac}`" @change="toggle(r)" /></td>
                <td><strong>{{ host(r.url) }}</strong></td>
                <td class="ellipsis muted scrape-url" :title="r.url">{{ r.url }}</td>
                <td v-if="block.list === portals" class="mono">{{ r.mac }}</td>
                <td>
                  <span v-if="r.known" class="badge">déjà ajoutée</span>
                  <span v-else-if="r.state === 'busy'" class="warn-text">ajout en cours…</span>
                  <span v-else-if="r.state === 'queued'" class="muted small">en attente</span>
                  <span v-else-if="r.state === 'cancelled'" class="muted small">arrêté</span>
                  <span v-else-if="r.state === 'skipped'" class="muted small" :title="r.message">ignoré : serveur banni</span>
                  <template v-else-if="r.state === 'done'">
                    <span class="badge ok">{{ r.streams.toLocaleString('fr-FR') }} flux</span>
                    <button class="btn" style="margin-left: 8px" @click="browse(r)">Parcourir</button>
                  </template>
                  <span v-else-if="r.state === 'failed'" class="error-text small">{{ r.message }}</span>
                  <span v-else class="muted small">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </template>
      </template>
    </template>

    <template v-if="watching.watches.length">
      <h2 class="scrape-title">Pages surveillées <span class="count">{{ watching.watches.length }}</span></h2>
      <table class="table">
        <thead>
          <tr>
            <th>Page</th>
            <th>Ajout</th>
            <th>Dernière lecture</th>
            <th class="num">Sources ajoutées</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="w in watching.watches" :key="w.id">
            <td>
              <strong>{{ host(w.url) }}</strong>
              <div class="ellipsis muted small scrape-url" :title="w.url">{{ w.url }}</div>
              <div v-if="w.last_page && w.last_page !== w.url" class="ellipsis muted small scrape-url" :title="w.last_page">arrivée à : {{ w.last_page }}</div>
            </td>
            <td class="small">{{ watchOptions(w) }}</td>
            <td>
              <span v-if="watching.running === w.id" class="warn-text"><span class="spinner"></span> lecture en cours… {{ watching.pages }} page(s) lue(s) · {{ watching.tried }} nouvelle(s) source(s) essayée(s) · {{ watching.added }} ajoutée(s)</span>
              <template v-else-if="w.last_check">
                {{ when(w.last_check) }}
                <div class="muted small">{{ w.last_pages }} page(s) lue(s) · {{ w.last_found }} nouvelle(s) source(s) · {{ w.last_added }} ajoutée(s)</div>
                <div v-if="w.last_error" class="error-text small">{{ w.last_error }}</div>
              </template>
              <span v-else class="muted small">dans la minute</span>
            </td>
            <td class="num">{{ w.added_total.toLocaleString('fr-FR') }}</td>
            <td class="actions">
              <button class="btn" :disabled="!!watching.running || running" @click="checkNow(w)">Lire maintenant</button>
              <button class="btn danger" @click="unwatch(w)">Ne plus surveiller</button>
            </td>
          </tr>
        </tbody>
      </table>
    </template>
  </section>
</template>
