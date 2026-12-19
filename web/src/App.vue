<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, attempt, notify, ui } from './api.js'
import ChannelsView from './components/ChannelsView.vue'
import PlaylistsView from './components/PlaylistsView.vue'
import StatusView from './components/StatusView.vue'
import EpgView from './components/EpgView.vue'
import ImportView from './components/ImportView.vue'
import EntryBrowser from './components/EntryBrowser.vue'
import PlayerModal from './components/PlayerModal.vue'
import { LANGS } from './tests.js'

const tabs = [
  { id: 'channels', label: 'Chaînes' },
  { id: 'playlists', label: 'Playlists M3U' },
  { id: 'stalker', label: 'Stalker' },
  { id: 'search', label: 'Recherche' },
  { id: 'import', label: 'Import général' },
  { id: 'epg', label: 'Guide TV' },
  { id: 'status', label: 'Flux actifs' },
]
const tab = ref('channels')

let activityTimer = null

/** Follows the background work of the server: often while something runs. */
async function pollActivity() {
  let delay = 10000
  try {
    const list = await api.get('/api/activity')
    // A task that was listed and no longer is has just ended.
    if (ui.activity.some((old) => !list.some((a) => a.kind === old.kind && a.name === old.name))) ui.activityEnded++
    ui.activity = list
    if (list.length) delay = 2000
  } catch {
    /* transient */
  }
  activityTimer = setTimeout(pollActivity, delay)
}

// Queued tests are summed up in one line: there may be dozens of them.
const queued = computed(() => ui.activity.filter((a) => a.job?.queued))
const active = computed(() => ui.activity.filter((a) => !a.job?.queued))
const queuedStreams = computed(() => queued.value.reduce((n, a) => n + a.job.total, 0))

function eta(job) {
  if (!job.done) return ''
  const left = ((Date.now() / 1000 - job.started_at) / job.done) * (job.total - job.done)
  if (left < 60) return 'moins d’une minute restante'
  if (left < 3600) return `environ ${Math.round(left / 60)} min restantes`
  return `environ ${Math.floor(left / 3600)} h ${Math.round((left % 3600) / 60)} min restantes`
}

const counts = (job) =>
  [
    [job.counts.good, 'bon(s)'],
    [job.counts.fair, 'moyen(s)'],
    [job.counts.poor, 'mauvais'],
    [job.counts.dead, 'hors service'],
  ]
    .filter(([n]) => n)
    .map(([n, label]) => `${n} ${label}`)
    .join(' · ')

onMounted(async () => {
  pollActivity()
  const info = await attempt(() => api.get('/api/info'))
  if (info) ui.info = info
})
onBeforeUnmount(() => clearTimeout(activityTimer))

/** Sets the default language: the server then leaves the other ones out everywhere. */
async function setLang(event) {
  const code = event.target.value
  const res = await attempt(() => api.put('/api/settings', { default_lang: code }))
  if (!res) {
    event.target.value = ui.info.default_lang || ''
    return
  }
  ui.info.default_lang = res.default_lang
  notify(res.default_lang ? `Langue par défaut : ${LANGS[res.default_lang] || res.default_lang}. Seuls les flux de cette langue sont affichés, testés et importés.` : 'Plus de langue par défaut : toutes les langues sont affichées.')
}

async function copyUrl() {
  try {
    await navigator.clipboard.writeText(ui.info.playlist_url)
    notify('URL copiée')
  } catch {
    notify('Copie impossible : sélectionnez l’URL à la main', 'error')
  }
}
</script>

<template>
  <header class="topbar">
    <div class="brand">tv<span>hub</span></div>
    <nav>
      <button v-for="t in tabs" :key="t.id" :class="{ active: tab === t.id }" @click="tab = t.id">
        {{ t.label }}
      </button>
    </nav>
    <div class="lang-setting" title="Avec une langue par défaut, les listes, les recherches, les tests et les imports ne gardent que les flux de cette langue. Les flux de langue inconnue sont écartés aussi.">
      <label for="default-lang">Langue par défaut</label>
      <select id="default-lang" :value="ui.info.default_lang || ''" @change="setLang">
        <option value="">Toutes les langues</option>
        <option v-for="(label, code) in LANGS" :key="code" :value="code">{{ code }} · {{ label }}</option>
        <option v-if="ui.info.default_lang && !LANGS[ui.info.default_lang]" :value="ui.info.default_lang">{{ ui.info.default_lang }}</option>
      </select>
    </div>
    <div class="output" v-if="ui.info.playlist_url">
      <label for="out-url">M3U à donner à vos lecteurs</label>
      <input id="out-url" readonly :value="ui.info.playlist_url" @focus="$event.target.select()" />
      <button class="btn" @click="copyUrl">Copier</button>
    </div>
  </header>

  <main :key="ui.info.default_lang || ''">
    <ChannelsView v-if="tab === 'channels'" @go-playlists="tab = 'playlists'" />
    <PlaylistsView v-else-if="tab === 'playlists'" key="m3u" kind="m3u" />
    <PlaylistsView v-else-if="tab === 'stalker'" key="stalker" kind="stalker" />
    <EntryBrowser v-else-if="tab === 'search'" />
    <ImportView v-else-if="tab === 'import'" @go-channels="tab = 'channels'" />
    <EpgView v-else-if="tab === 'epg'" />
    <StatusView v-else />
  </main>

  <PlayerModal v-if="ui.player" :title="ui.player.title" :url="ui.player.url" @close="ui.player = null" />

  <footer v-if="ui.activity.length" class="activity" aria-live="off">
    <div v-for="a in active" :key="a.kind + a.name" class="activity-row">
      <span class="spinner"></span>
      <template v-if="a.kind === 'test'">
        <strong>Test de « {{ a.name }} »</strong>
        <template v-if="true">
          <div class="progress"><span :style="{ width: (a.job.done / a.job.total) * 100 + '%' }"></span></div>
          <span>{{ a.job.done.toLocaleString('fr-FR') }} / {{ a.job.total.toLocaleString('fr-FR') }}</span>
          <span v-if="a.job.current" class="muted ellipsis">en cours : {{ a.job.current }}</span>
          <span v-if="counts(a.job)" class="muted">{{ counts(a.job) }}</span>
          <span class="muted">{{ a.job.limit }} en parallèle<template v-if="eta(a.job)"> · {{ eta(a.job) }}</template></span>
        </template>
      </template>
      <template v-else>
        <strong>Guide TV « {{ a.name }} »</strong>
        <span class="muted">téléchargement et lecture des programmes…</span>
      </template>
    </div>
    <div v-if="queued.length" class="activity-row" :title="queued.map((a) => `${a.name} : ${a.job.total} flux`).join('\n')">
      <span class="spinner idle"></span>
      <strong>{{ queued.length }} test{{ queued.length > 1 ? 's' : '' }} en attente</strong>
      <span class="muted">{{ queuedStreams.toLocaleString('fr-FR') }} flux</span>
      <span class="muted ellipsis wide">{{ queued.map((a) => a.name).join(', ') }}</span>
    </div>
  </footer>

  <div class="toasts" :class="{ raised: ui.activity.length }" aria-live="polite">
    <div v-for="t in ui.toasts" :key="t.id" class="toast" :class="t.type">{{ t.message }}</div>
  </div>
</template>
