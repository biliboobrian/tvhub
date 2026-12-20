<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, attempt, notify, play, ui } from '../api.js'
import { QUALITIES, VERDICTS, codecs, langLabel, mbps, profileLabel, quality, summary, when } from '../tests.js'

// Without a playlist, the browser searches every playlist and Stalker box.
const props = defineProps({ playlist: { type: Object, default: null } })
const emit = defineEmits(['back'])
const everywhere = !props.playlist
const base = everywhere ? '/api/search' : `/api/playlists/${props.playlist.id}`
const entriesUrl = everywhere ? base : `${base}/entries`
const idsUrl = everywhere ? `${base}/ids` : `${base}/entry-ids`
/** The most streams one click may send to the test from the global search. */
const MAX_GLOBAL_TEST = 5000

const ALL = '\u0000all'
const PAGE_SIZES = [50, 100, 200, 500]
const pageSize = ref(100)

// The search, its filters and the page are part of the address: a reload
// or a shared link shows the same streams.
const route = useRoute()
const router = useRouter()
const fromUrl = (key, fallback = '') => (typeof route.query[key] === 'string' ? route.query[key] : fallback)
const screen = route.name // filters are only read and written on this screen
const MEASURES = ['quality', 'codec', 'bitrate', 'stability', 'imported']

const items = ref([])
const total = ref(0)
const groups = ref([])
const channels = ref([])
const q = ref(fromUrl('q'))
const group = ref(fromUrl('groupe', ALL))
const verdict = ref(fromUrl('verdict'))
const lang = ref(fromUrl('langue', ALL))
const languages = ref([]) // [{ lang, count }], '' = unknown
// Filters on what the tests measured, and on what is already imported.
const measures = reactive(Object.fromEntries(MEASURES.map((k) => [k, fromUrl(k)])))
const page = ref(Math.max(0, (parseInt(fromUrl('page'), 10) || 1) - 1))
const selected = reactive(new Set()) // entry ids, kept across pages and filters
const target = ref('') // channel receiving the sources
const busy = ref(false)

// Stream tests
const test = reactive({ parallel: 3, seconds: 10 })
const job = ref(null) // current or last test run
const totals = ref({}) // verdict -> number of entries, whole playlist
let poll = null

const pages = computed(() => Math.max(1, Math.ceil(total.value / pageSize.value)))
const pageAllSelected = computed(() => items.value.length > 0 && items.value.every((e) => selected.has(e.id)))
const tested = computed(() => Object.entries(totals.value).reduce((n, [k, v]) => (k === 'untested' ? n : n + v), 0))

const eta = computed(() => {
  const j = job.value
  if (!j?.running || !j.done) return ''
  const elapsed = Date.now() / 1000 - j.started_at
  const left = (elapsed / j.done) * (j.total - j.done)
  if (left < 90) return `encore ${Math.ceil(left)} s`
  if (left < 5400) return `encore ${Math.ceil(left / 60)} min`
  return `encore ${(left / 3600).toFixed(1)} h`
})

/** How long testing `n` streams takes with the current settings. */
function estimate(n) {
  const s = (n * (test.seconds + 3)) / test.parallel
  if (s < 90) return `${Math.ceil(s)} s`
  if (s < 5400) return `${Math.ceil(s / 60)} min`
  return `${(s / 3600).toFixed(1)} h`
}

function filterParams(extra = {}) {
  const p = new URLSearchParams(extra)
  if (q.value.trim()) p.set('q', q.value.trim())
  if (group.value !== ALL) p.set('group', group.value)
  if (verdict.value) p.set('verdict', verdict.value)
  if (lang.value !== ALL) p.set('lang', lang.value)
  for (const [k, v] of Object.entries(measures)) if (v) p.set(k, v)
  return p
}

/** Filters the test endpoint cannot apply by itself. */
const advanced = computed(() => lang.value !== ALL || Object.values(measures).some(Boolean))
const filtered = computed(() => advanced.value || q.value.trim() !== '' || group.value !== ALL || verdict.value !== '')

/** What the address says of the filters and of the page. */
function urlQuery() {
  const out = {}
  if (q.value.trim()) out.q = q.value.trim()
  if (group.value !== ALL) out.groupe = group.value
  if (verdict.value) out.verdict = verdict.value
  if (lang.value !== ALL) out.langue = lang.value
  for (const k of MEASURES) if (measures[k]) out[k] = measures[k]
  if (page.value) out.page = String(page.value + 1)
  return out
}
const same = (a, b) => Object.keys(a).length === Object.keys(b).length && Object.keys(a).every((k) => a[k] === b[k])
watch([q, group, verdict, lang, measures, page], () => {
  const query = urlQuery()
  if (route.name === screen && !same(query, route.query)) router.replace({ query })
})
// The tab clicked again: its address has no filter left, neither has the list.
watch(() => route.query, (query) => {
  if (route.name !== screen || Object.keys(query).length || same(urlQuery(), {})) return
  resetFilters()
  page.value = 0
})

function resetFilters() {
  q.value = ''
  group.value = ALL
  verdict.value = ''
  lang.value = ALL
  Object.assign(measures, { quality: '', codec: '', bitrate: '', stability: '', imported: '' })
}

async function loadLanguages() {
  languages.value = (await attempt(() => api.get(`${base}/languages`))) || languages.value
}

const loading = ref(false)
let loadSeq = 0

async function load() {
  const seq = ++loadSeq
  // The global search waits for a name or a filter: it reads every source.
  if (everywhere && !filtered.value) {
    items.value = []
    total.value = 0
    loading.value = false
    return
  }
  loading.value = true
  const res = await attempt(() =>
    api.get(`${entriesUrl}?${filterParams({ limit: pageSize.value, offset: page.value * pageSize.value })}`),
  )
  if (seq !== loadSeq) return // a newer search is on its way
  loading.value = false
  if (res) {
    items.value = res.items
    total.value = res.total
  }
}

let debounce = null
watch(q, () => {
  clearTimeout(debounce)
  debounce = setTimeout(() => {
    page.value = 0
    load()
  }, everywhere ? 500 : 250)
})
watch([group, verdict, lang, measures], () => {
  page.value = 0
  load()
})
watch(page, load)
watch(pageSize, () => (page.value === 0 ? load() : (page.value = 0)))

function goToPage(event) {
  const n = Math.round(Number(event.target.value))
  if (n >= 1) page.value = Math.min(n, pages.value) - 1
  event.target.value = page.value + 1
}

// Untested streams cannot become sources: remember which of the streams
// seen so far lack a test, to say so before the server refuses.
const untestedIds = reactive(new Set())
watch(items, (list) => {
  for (const e of list) e.test ? untestedIds.delete(e.id) : untestedIds.add(e.id)
})
const untestedSelected = computed(() => [...selected].filter((id) => untestedIds.has(id)).length)

function toggle(e) {
  selected.has(e.id) ? selected.delete(e.id) : selected.add(e.id)
}

function togglePage() {
  const all = pageAllSelected.value
  for (const e of items.value) all ? selected.delete(e.id) : selected.add(e.id)
}

async function selectAllResults() {
  const ids = await attempt(() => api.get(`${idsUrl}?${filterParams()}`))
  if (ids) for (const id of ids) selected.add(id)
}

// ------------------------------------------------------------- stream tests

async function loadTest() {
  if (everywhere) return // the tests of each playlist are followed in the footer
  try {
    const res = await api.get(`${base}/test`)
    const wasRunning = job.value?.running
    const progressed = res.job && job.value && res.job.done !== job.value.done
    job.value = res.job
    totals.value = res.totals
    if (progressed || (wasRunning && !res.job?.running)) load()
    if (wasRunning && !res.job?.running) loadLanguages() // tests read the language of the audio tracks
    if (wasRunning && res.job && !res.job.running) {
      notify(res.job.cancelled ? 'Test interrompu' : `Test terminé : ${res.job.counts.good || 0} bon(s) flux sur ${res.job.total}`)
      if (res.job.limit < res.job.parallel) notify(`Votre fournisseur n’accepte que ${res.job.limit} connexion(s) à la fois : utilisez ${res.job.limit} en parallèle la prochaine fois`)
      if (res.job.added) notify(`Import automatique : ${describeImport(res.job.added)}`)
    }
  } catch {
    /* transient */
  }
}

/** Tests the selection, the streams shown by the filters, or one stream. */
async function startTest(scope, entry = null) {
  const body = { parallel: Number(test.parallel) || 3, seconds: Number(test.seconds) || 10 }
  let count
  if (scope === 'entry') {
    body.entry_ids = [entry.id]
    count = body.parallel = 1
  } else if (scope === 'selection') {
    body.entry_ids = [...selected]
    count = selected.size
  } else if (advanced.value || everywhere) {
    const ids = await attempt(() => api.get(`${idsUrl}?${filterParams()}`))
    if (!ids?.length) return
    body.entry_ids = ids
    count = ids.length
  } else {
    if (q.value.trim()) body.q = q.value.trim()
    if (group.value !== ALL) body.group = group.value
    if (verdict.value) body.verdict = verdict.value
    count = total.value
  }
  if (count > 200 && !confirm(`Tester ${count.toLocaleString('fr-FR')} flux prendra environ ${estimate(count)} et ouvrira ${body.parallel} connexions simultanées chez votre fournisseur. Continuer ?`)) return
  if (everywhere) {
    const res = await attempt(() => api.post('/api/search/test', body))
    if (!res) return
    notify(`Test de ${res.streams.toLocaleString('fr-FR')} flux lancé sur ${res.playlists} source(s)`)
    if (res.busy) notify(`${res.busy} flux laissés de côté : leur source est déjà en cours de test`, 'error')
    return
  }
  const started = await attempt(() => api.post(`${base}/test`, body))
  if (started) {
    job.value = started
    notify(scope === 'entry' ? `Test de « ${entry.name} » lancé` : `Test de ${started.total.toLocaleString('fr-FR')} flux lancé`)
  }
}

async function cancelTest() {
  await attempt(() => api.del(`${base}/test`))
  loadTest()
}

// Import of the tested streams into their corresponding channels
const importOpts = reactive({ min: 'good', sort: true, create: true })
const history = ref(null) // { entry, records } shown in a dialog

function describeImport(res) {
  const parts = []
  if (res.sources) parts.push(`${res.sources} source(s) ajoutée(s) à ${res.channels} chaîne(s)`)
  if (res.created) parts.push(`${res.created} chaîne(s) créée(s)`)
  if (res.sorted) parts.push(`${res.sorted} chaîne(s) reclassée(s) par performance`)
  if (parts.length) return parts.join(', ')
  return importOpts.create ? 'Rien à importer : tout est déjà en place' : 'Rien à importer : aucune chaîne existante ne correspond (cochez « créer les chaînes manquantes »)'
}

async function showHistory(e) {
  const records = await attempt(() => api.get(`/api/entries/${e.id}/tests`))
  if (records) history.value = { entry: e, records }
}

// ------------------------------------------------------- channels / sources

async function reloadChannels() {
  channels.value = (await attempt(() => api.get('/api/channels'))) || channels.value
}

async function runImport(body, message) {
  busy.value = true
  const res = await attempt(() => api.post('/api/channels/import', { entry_ids: [...selected], ...body }))
  busy.value = false
  if (!res) return
  notify(message(res.channel_ids.length))
  selected.clear()
  reloadChannels()
  load()
}

function createSeparate() {
  const n = selected.size
  if (n > 50 && !confirm(`Créer ${n} chaînes ?`)) return
  runImport({ mode: 'separate' }, (count) => `${count} chaîne(s) créée(s)`)
}

function createMerged() {
  const first = items.value.find((e) => selected.has(e.id))
  const name = prompt(`Nom de la chaîne qui regroupera ces ${selected.size} sources :`, first?.name || '')
  if (name === null) return
  const n = selected.size
  runImport({ mode: 'merge', name }, (count) =>
    count > 1 ? `${count} chaînes créées pour ${n} source(s) : une par jeu de caractéristiques` : `Chaîne créée avec ${n} source(s)`,
  )
}

function appendTo() {
  const n = selected.size
  const channel = channels.value.find((c) => c.id === target.value)
  runImport({ mode: 'append', channel_id: target.value }, (count) =>
    count > 1
      ? `${n} source(s) réparties sur ${count} chaînes « ${channel?.name} » : les flux aux caractéristiques différentes ont leur propre chaîne`
      : `${n} source(s) ajoutée(s) à « ${channel?.name} »`,
  )
}

/** Creates the channel of a quality that does not exist yet, from one stream. */
async function createVariant(e) {
  const res = await attempt(() => api.post('/api/channels/import', { entry_ids: [e.id], mode: 'merge', name: e.match.create }))
  if (!res) return
  notify(`Chaîne « ${e.match.create} » créée`)
  reloadChannels()
  load()
}

/** Adds one stream to the channel it corresponds to. */
async function addToMatch(e) {
  const res = await attempt(() => api.post('/api/channels/import', { entry_ids: [e.id], mode: 'append', channel_id: e.match.channel_id }))
  if (!res) return
  notify(`Source ajoutée à « ${e.match.channel_name} »`)
  e.match.already = true
}

/** Adds the streams that tested well to their corresponding channels. */
async function importMatching() {
  const which = importOpts.min === 'fair' ? '« Bon » ou « Moyen »' : '« Bon »'
  const order = importOpts.sort ? '\nLes sources de ces chaînes seront classées de la meilleure à la moins bonne.' : ''
  if (!confirm(`Ajouter les flux jugés ${which} de cette playlist comme sources de leur chaîne correspondante ?${order}`)) return
  const res = await attempt(() => api.post(`${base}/add-matching`, { min_verdict: importOpts.min, sort: importOpts.sort, create: importOpts.create }))
  if (!res) return
  notify(describeImport(res))
  reloadChannels()
  load()
}

onMounted(async () => {
  load()
  loadTest()
  poll = setInterval(loadTest, 2000)
  loadLanguages()
  if (!everywhere) groups.value = (await attempt(() => api.get(`${base}/groups`))) || []
  reloadChannels()
})

// Global search: the results are read again when a test shown in the footer ends.
if (everywhere) {
  watch(() => ui.activityEnded, () => load())
}
onBeforeUnmount(() => clearInterval(poll))
</script>

<template>
  <section>
    <div class="section-head">
      <button v-if="!everywhere" class="btn" @click="emit('back')">← Playlists</button>
      <h1>{{ everywhere ? 'Recherche dans toutes les sources' : playlist.name }} <span v-if="!everywhere || filtered" class="count">{{ loading ? '…' : total.toLocaleString('fr-FR') }}</span></h1>
      <span class="spacer"></span>
      <button v-if="filtered" class="btn" @click="resetFilters">Effacer les filtres</button>
    </div>

    <!-- stream tests -->
    <div class="testbar">
      <template v-if="job?.running">
        <strong>Test en cours</strong>
        <div class="progress" role="progressbar" :aria-valuenow="job.done" :aria-valuemax="job.total">
          <span :style="{ width: (job.done / job.total) * 100 + '%' }"></span>
        </div>
        <span>{{ job.done.toLocaleString('fr-FR') }} / {{ job.total.toLocaleString('fr-FR') }}</span>
        <span v-if="job.queued" class="muted small">En attente : une autre playlist est en cours de test.</span>
        <span v-else class="muted small">{{ job.limit }} en parallèle · {{ eta }}</span>
        <span v-if="job.limit < job.parallel" class="warn-text small">Votre fournisseur limite les connexions simultanées : tests ramenés de {{ job.parallel }} à {{ job.limit }} en parallèle, les flux coupés sont retestés.</span>
        <span class="spacer"></span>
        <button class="btn danger" @click="cancelTest">Arrêter</button>
      </template>
      <template v-else>
        <strong>Tester les flux</strong>
        <label>en parallèle <input v-model="test.parallel" type="number" min="1" max="16" /></label>
        <label>durée par flux <input v-model="test.seconds" type="number" min="4" max="120" /> s</label>
        <button v-if="selected.size" class="btn primary" @click="startTest('selection')">
          Tester la sélection ({{ selected.size }})
        </button>
        <button v-if="!everywhere || (filtered && total <= MAX_GLOBAL_TEST)" class="btn" :class="{ primary: !selected.size }" :disabled="!total" @click="startTest('filter')">
          Tester les {{ total.toLocaleString('fr-FR') }} flux affichés
        </button>
        <span v-if="!everywhere || selected.size || (filtered && total <= MAX_GLOBAL_TEST)" class="muted small">≈ {{ estimate(selected.size || total) }}</span>
        <span v-if="everywhere" class="muted small">Playlists M3U et boîtiers Stalker confondus ; chaque source est testée à son tour.</span>
        <span class="spacer"></span>
      </template>
      <div v-if="tested && !job?.running" class="summary import">
        <strong>Importer dans les chaînes correspondantes</strong>
        <select v-model="importOpts.min" aria-label="Flux à importer">
          <option value="good">les flux « Bon » ({{ totals.good || 0 }})</option>
          <option value="fair">les flux « Bon » et « Moyen » ({{ (totals.good || 0) + (totals.fair || 0) }})</option>
        </select>
        <label class="check" title="Dans chaque chaîne concernée : les flux qui marchent, du meilleur score au moins bon, puis les non testés, puis ceux hors service">
          <input v-model="importOpts.sort" type="checkbox" /> classer les sources par performance
        </label>
        <label class="check" title="Un flux sans chaîne à son nom, ou dont la chaîne n’existe que dans une autre qualité, donne une nouvelle chaîne nommée d’après la qualité mesurée">
          <input v-model="importOpts.create" type="checkbox" /> créer les chaînes manquantes
        </label>
        <button class="btn primary" @click="importMatching">Importer</button>
      </div>
      <div v-if="tested" class="summary">
        <span v-for="(v, key) in VERDICTS" :key="key" class="badge" :class="v.css">{{ v.label }} : {{ totals[key] || 0 }}</span>
        <span class="muted small">{{ totals.untested || 0 }} non testé(s)</span>
      </div>
    </div>

    <div class="selection-bar" :class="{ active: selected.size }">
      <template v-if="selected.size">
        <strong>{{ selected.size }} flux sélectionné{{ selected.size > 1 ? 's' : '' }}</strong>
        <button class="btn" :class="{ primary: untestedSelected }" :disabled="job?.running" :title="job?.running ? 'Un test est déjà en cours' : 'Débit réel, qualité et stabilité des flux cochés'" @click="startTest('selection')">
          Tester la stabilité
        </button>
        <span v-if="untestedSelected" class="muted small">
          {{ untestedSelected }} flux non testé{{ untestedSelected > 1 ? 's' : '' }} : testez-les avant de les ajouter à une chaîne.
        </span>
        <template v-else>
        <button class="btn primary" :disabled="busy" @click="createSeparate">
          {{ selected.size > 1 ? `Créer ${selected.size} chaînes` : 'Créer la chaîne' }}
        </button>
        <button v-if="selected.size > 1" class="btn" :disabled="busy" @click="createMerged" title="Une seule chaîne, chaque flux devient une source de secours">
          Créer 1 chaîne multi-sources
        </button>
        <span class="join">
          <select v-model="target" aria-label="Chaîne existante">
            <option value="" disabled>Ajouter à une chaîne…</option>
            <option v-for="c in channels" :key="c.id" :value="c.id">{{ c.number ? `${c.number} · ` : '' }}{{ c.name }}{{ profileLabel(c) ? ` — ${profileLabel(c)}` : '' }}</option>
          </select>
          <button class="btn" :disabled="busy || target === ''" @click="appendTo">Ajouter comme source</button>
        </span>
        </template>
        <span class="spacer"></span>
        <button class="btn ghost" @click="selected.clear()">Tout désélectionner</button>
      </template>
      <template v-else>
        <span class="muted">Cochez des flux pour les tester, puis pour en faire des chaînes ou les ajouter comme sources à une chaîne existante.</span>
        <span class="spacer"></span>
      </template>
      <button v-if="total > items.length && total <= 5000" class="btn ghost" @click="selectAllResults">
        Sélectionner les {{ total.toLocaleString('fr-FR') }} résultats
      </button>
    </div>

    <table class="table">
      <thead>
        <tr>
          <th class="check"><input type="checkbox" :checked="pageAllSelected" aria-label="Sélectionner la page" @change="togglePage" /></th>
          <th></th>
          <th>Nom</th>
          <th>Langue</th>
          <th>Test</th>
          <th>Qualité</th>
          <th class="num">Débit réel</th>
          <th>Stabilité</th>
          <th>Chaîne correspondante</th>
          <th></th>
        </tr>
        <tr class="filters">
          <th></th>
          <th></th>
          <th>
            <input v-model="q" type="search" :placeholder="everywhere ? 'Rechercher un flux : TF1, bein sport…' : 'Rechercher un nom'" aria-label="Filtrer par nom" />
            <select v-if="!everywhere" v-model="group" aria-label="Filtrer par groupe">
              <option :value="ALL">Tous les groupes</option>
              <option v-for="g in groups" :key="g.group" :value="g.group">{{ g.group || '(sans groupe)' }} — {{ g.count }}</option>
            </select>
          </th>
          <th>
            <select v-model="lang" aria-label="Filtrer par langue">
              <option v-if="!ui.info.default_lang" :value="ALL">Toutes</option>
              <option v-else :value="ALL">{{ ui.info.default_lang }} · {{ langLabel(ui.info.default_lang) }}</option>
              <option v-for="l in ui.info.default_lang ? [] : languages" :key="l.lang" :value="l.lang">{{ l.lang ? `${l.lang} · ${langLabel(l.lang)}` : 'Inconnue' }} — {{ l.count }}</option>
            </select>
          </th>
          <th>
            <select v-model="verdict" aria-label="Filtrer par résultat du test">
              <option value="">Tous</option>
              <option v-for="(v, key) in VERDICTS" :key="key" :value="key">{{ v.label }}<template v-if="!everywhere"> — {{ totals[key] || 0 }}</template></option>
              <option value="untested">Non testés<template v-if="!everywhere"> — {{ totals.untested || 0 }}</template></option>
            </select>
          </th>
          <th>
            <select v-model="measures.quality" aria-label="Filtrer par qualité">
              <option value="">Toutes</option>
              <option v-for="ql in QUALITIES" :key="ql" :value="ql">{{ ql }}</option>
            </select>
            <select v-model="measures.codec" aria-label="Filtrer par codec vidéo">
              <option value="">Tous les codecs</option>
              <option value="h264">H264</option>
              <option value="hevc">HEVC</option>
              <option value="mpeg2">MPEG-2</option>
              <option value="av1">AV1</option>
            </select>
          </th>
          <th>
            <select v-model="measures.bitrate" aria-label="Filtrer par débit">
              <option value="">Tous</option>
              <option value="ok">Correct</option>
              <option value="low">Un peu faible</option>
              <option value="very_low">Trop faible</option>
            </select>
          </th>
          <th>
            <select v-model="measures.stability" aria-label="Filtrer par stabilité">
              <option value="">Toutes</option>
              <option value="stable">Stable</option>
              <option value="unstable">Instable</option>
            </select>
          </th>
          <th>
            <select v-model="measures.imported" aria-label="Filtrer par utilisation">
              <option value="">Tous</option>
              <option value="no">Pas encore dans une chaîne</option>
              <option value="yes">Déjà source d’une chaîne</option>
              <option value="known">Chaîne présente dans l’onglet Chaînes</option>
              <option value="unknown">Chaîne absente de l’onglet Chaînes</option>
            </select>
          </th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="e in items" :key="e.id" :class="{ selected: selected.has(e.id) }" @click="toggle(e)">
          <td class="check"><input type="checkbox" :checked="selected.has(e.id)" :aria-label="`Sélectionner ${e.name}`" @click.stop @change="toggle(e)" /></td>
          <td class="logo"><img v-if="/^https?:\/\//.test(e.logo)" :key="e.logo" :src="e.logo" alt="" loading="lazy" referrerpolicy="no-referrer" @error="$event.target.style.visibility = 'hidden'" /></td>
          <td :title="e.url">
            <strong>{{ e.name }}</strong>
            <div v-if="everywhere" class="small"><span class="badge">{{ e.playlist_kind === 'stalker' ? 'Stalker' : 'M3U' }}</span> {{ e.playlist_name }}</div>
            <div class="muted small">{{ e.group }}</div>
          </td>
          <td>
            <span v-if="e.lang" class="badge" :title="langLabel(e.lang)">{{ e.lang }}</span>
            <span v-else class="muted small">—</span>
            <div v-if="e.test?.languages?.length" class="muted small" title="Langues des pistes audio vues par le test">audio : {{ e.test.languages.join(', ') }}</div>
          </td>

          <template v-if="e.test">
            <td>
              <button class="badge" :class="VERDICTS[e.test.verdict].css" title="Voir l’historique des tests" @click.stop="showHistory(e)">
                {{ VERDICTS[e.test.verdict].label }}<template v-if="e.test.ok"> · {{ e.test.score }}</template>
              </button>
              <div class="muted small">{{ when(e.tested_at) }}</div>
            </td>
            <template v-if="e.test.ok">
              <td>
                {{ quality(e.test) }}
                <div class="muted small">{{ codecs(e.test) }}</div>
              </td>
              <td class="num">
                {{ mbps(e.test.bitrate_kbps) }} Mb/s
                <div v-if="e.test.bitrate_level === 'ok'" class="small ok-text">correct</div>
                <div v-else-if="e.test.bitrate_level" class="small" :class="e.test.bitrate_level === 'low' ? 'warn-text' : 'error-text'">
                  {{ e.test.bitrate_level === 'low' ? 'un peu faible' : 'trop faible' }} (≥ {{ mbps(e.test.expected_kbps) }})
                </div>
              </td>
              <td class="notes">
                <span :class="e.test.stable ? 'ok-text' : 'error-text'">{{ e.test.stable ? 'Stable' : 'Instable' }}</span>
                <div v-if="e.test.notes?.length" class="muted small clamp2" :title="e.test.notes.join('\n')">{{ e.test.notes.join(' · ') }}</div>
              </td>
            </template>
            <td v-else colspan="3" class="notes error-text small"><div class="clamp3" :title="e.test.error">{{ e.test.error }}</div></td>
          </template>
          <td v-else colspan="4" class="muted small">Non testé</td>

          <td>
            <span v-if="!e.test" class="muted small">à tester avant de l’ajouter</span>
            <template v-else-if="e.match?.create">
              <span class="muted">à créer :</span> {{ e.match.create }}
              <div class="muted small">{{ e.match.profile }}</div>
              <div class="muted small">« {{ e.match.sibling }} » existe avec d’autres caractéristiques</div>
            </template>
            <template v-else-if="e.match">
              {{ e.match.channel_name }}
              <div v-if="e.match.channel_profile" class="muted small">{{ e.match.channel_profile }}</div>
              <div v-if="e.match.already" class="muted small">déjà une de ses sources</div>
              <div v-else-if="e.test?.verdict === 'good'" class="ok-text small">bonne source à ajouter</div>
              <div v-else-if="e.test && e.test.verdict !== 'fair'" class="error-text small">à éviter</div>
            </template>
            <span v-else-if="!e.test" class="muted small">à tester avant de l’ajouter</span>
            <span v-else class="muted small">aucune — sera créée à l’import</span>
          </td>
          <td class="actions">
            <button v-if="!e.test" class="btn primary" :disabled="job?.running" :title="job?.running ? 'Un test est déjà en cours' : 'Mesurer le débit réel, la qualité et la stabilité de ce flux'" @click.stop="startTest('entry', e)">Tester</button>
            <button v-else-if="e.match?.create" class="btn" :class="{ primary: e.test?.verdict === 'good' }" @click.stop="createVariant(e)">Créer la chaîne</button>
            <button v-else-if="e.match && !e.match.already" class="btn" :class="{ primary: e.test?.verdict === 'good' }" @click.stop="addToMatch(e)">
              Ajouter à la chaîne
            </button>
            <button v-if="e.test" class="btn" :disabled="job?.running" :title="job?.running ? 'Un test est déjà en cours' : 'Mesurer le débit réel, la qualité et la stabilité de ce flux'" @click.stop="startTest('entry', e)">Tester</button>
            <button class="btn" @click.stop="play(e.name, `/api/preview/${e.id}`)">Aperçu</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-if="loading && !items.length" class="empty">Recherche en cours…</p>
    <p v-else-if="everywhere && !filtered" class="empty">Saisissez un nom de chaîne, ou choisissez un filtre, pour chercher dans toutes vos playlists M3U et tous vos boîtiers Stalker.</p>
    <p v-else-if="!items.length" class="empty">Aucun flux ne correspond.</p>

    <div v-if="history" class="backdrop" @click.self="history = null">
      <div class="modal wide" role="dialog" aria-modal="true">
        <div class="modal-head">
          <h2>Tests de « {{ history.entry.name }} »</h2>
          <button class="btn ghost" @click="history = null">Fermer</button>
        </div>
        <table class="table">
          <thead><tr><th>Date</th><th>Résultat</th><th>Mesures</th><th>Remarques</th></tr></thead>
          <tbody>
            <tr v-for="(h, i) in history.records" :key="i">
              <td>{{ when(h.tested_at) }}</td>
              <td><span class="badge" :class="VERDICTS[h.result.verdict].css">{{ VERDICTS[h.result.verdict].label }}<template v-if="h.result.ok"> · {{ h.result.score }}</template></span></td>
              <td>{{ summary(h.result) }}<div v-if="h.result.ok" class="muted small">{{ codecs(h.result) }}</div></td>
              <td class="notes muted small"><div v-for="n in h.result.ok ? h.result.notes : []" :key="n">{{ n }}</div></td>
            </tr>
          </tbody>
        </table>
        <p class="muted small">Les {{ history.records.length > 1 ? history.records.length + ' derniers tests sont conservés' : 'résultats sont conservés' }} (30 au maximum par flux).</p>
      </div>
    </div>

    <div v-if="total > PAGE_SIZES[0]" class="pager">
      <button class="btn" :disabled="page === 0" title="Première page" @click="page = 0">«</button>
      <button class="btn" :disabled="page === 0" @click="page--">← Précédent</button>
      <label>Page <input :key="page" type="number" min="1" :max="pages" :value="page + 1" aria-label="Aller à la page" @change="goToPage" /> / {{ pages.toLocaleString('fr-FR') }}</label>
      <button class="btn" :disabled="page >= pages - 1" @click="page++">Suivant →</button>
      <button class="btn" :disabled="page >= pages - 1" title="Dernière page" @click="page = pages - 1">»</button>
      <label>
        <select v-model.number="pageSize" aria-label="Flux par page">
          <option v-for="n in PAGE_SIZES" :key="n" :value="n">{{ n }} par page</option>
        </select>
      </label>
      <span class="small">{{ total.toLocaleString('fr-FR') }} flux</span>
    </div>
  </section>
</template>
