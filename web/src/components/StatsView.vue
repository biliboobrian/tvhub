<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api.js'
import { LANGS, VERDICTS } from '../tests.js'

const st = ref(null)
const failed = ref(false)
let timer = null

async function refresh() {
  try {
    st.value = await api.get('/api/stats')
    failed.value = false
  } catch {
    failed.value = true
  }
}

onMounted(() => {
  refresh()
  timer = setInterval(refresh, 30000)
})
onBeforeUnmount(() => clearInterval(timer))

const n = (v) => (v || 0).toLocaleString('fr-FR')
const pct = (part, whole) => (whole ? `${Math.round((part / whole) * 100)} %` : '—')

function size(bytes) {
  if (bytes >= 1 << 30) return `${(bytes / (1 << 30)).toFixed(1).replace('.', ',')} Go`
  return `${Math.round(bytes / (1 << 20)).toLocaleString('fr-FR')} Mo`
}

function since(ts) {
  const s = Math.max(0, Math.floor(Date.now() / 1000 - ts))
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`
  return `${Math.floor(s / 86400)} j ${Math.floor((s % 86400) / 3600)} h`
}

/** At most `max` bars, the rest summed up in a last one; shares of the whole. */
function bars(list, name, max = 10) {
  const rows = (list || []).map((c) => ({ label: name(c.label), n: c.n }))
  const shown = rows.slice(0, max)
  const rest = rows.slice(max).reduce((sum, r) => sum + r.n, 0)
  if (rest) shown.push({ label: `Autres (${rows.length - max})`, n: rest })
  const total = rows.reduce((sum, r) => sum + r.n, 0)
  const top = Math.max(1, ...shown.map((r) => r.n))
  return shown.map((r) => ({ ...r, width: (r.n / top) * 100, share: pct(r.n, total) }))
}

const VERDICT_ORDER = ['good', 'fair', 'poor', 'dead']
/** The verdicts, always in the same order, with what was never tested. */
function verdicts(list, whole) {
  const by = Object.fromEntries((list || []).map((c) => [c.label, c.n]))
  const rows = VERDICT_ORDER.map((v) => ({ key: v, label: VERDICTS[v].label, n: by[v] || 0 }))
  const tested = rows.reduce((sum, r) => sum + r.n, 0)
  rows.push({ key: 'none', label: 'Non testé', n: Math.max(0, whole - tested) })
  return rows.map((r) => ({ ...r, width: whole ? (r.n / whole) * 100 : 0, share: pct(r.n, whole) }))
}

/** "3 h 12", "45 min" */
function duration(seconds) {
  const m = Math.round(seconds / 60)
  if (m < 60) return `${m} min`
  return `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, '0')}`
}

/** The last days, the ones without playback included, as columns. */
const days = computed(() => {
  const h = st.value?.history
  if (!h) return []
  const by = Object.fromEntries(h.days.map((d) => [d.day, d]))
  const out = []
  for (let i = 13; i >= 0; i--) {
    const date = new Date()
    date.setDate(date.getDate() - i)
    const key = `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
    const d = by[key] || { seconds: 0, stalled: 0, failed: 0 }
    out.push({ ...d, key, label: date.toLocaleDateString('fr-FR', { day: 'numeric', month: 'numeric' }), long: date.toLocaleDateString('fr-FR', { weekday: 'long', day: 'numeric', month: 'long' }) })
  }
  const top = Math.max(1, ...out.map((d) => d.seconds))
  return out.map((d) => ({ ...d, height: (d.seconds / top) * 100 }))
})

const when = (ts) => new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })

const lang = (code) => (code ? (LANGS[code] ? `${code} · ${LANGS[code]}` : code) : 'Inconnue')
const or = (empty) => (label) => label || empty

const breakdowns = computed(() => {
  const s = st.value
  if (!s) return []
  return [
    { title: 'Flux des playlists par langue', unit: 'flux', rows: bars(s.entry_langs, lang, 12) },
    { title: 'Chaînes par qualité', unit: 'chaînes', rows: bars(s.channel_quality, or('Non mesurée')) },
    { title: 'Chaînes par codec', unit: 'chaînes', rows: bars(s.channel_codecs, or('Non mesuré')) },
    { title: 'Chaînes par langue', unit: 'chaînes', rows: bars(s.channel_langs, lang) },
    { title: 'Chaînes par groupe', unit: 'chaînes', rows: bars(s.channel_groups, or('Sans groupe')) },
    { title: 'Sources par chaîne', unit: 'chaînes', rows: bars(s.sources_per_channel, (l) => `${l} source${l === '1' || l === '0' ? '' : 's'}`) },
  ].filter((b) => b.rows.length)
})

const status = computed(() => {
  const s = st.value
  if (!s) return []
  return [
    { title: 'Résultat des tests · flux des playlists', whole: s.entries, rows: verdicts(s.entry_verdicts, s.entries) },
    { title: 'Résultat des tests · sources des chaînes', whole: s.sources, rows: verdicts(s.source_verdicts, s.sources) },
  ].filter((b) => b.whole)
})
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Statistiques</h1>
      <span class="muted">Chiffres de toute la base, sans tenir compte de la langue par défaut. Mis à jour toutes les 30 secondes.</span>
      <button class="btn" @click="refresh">Actualiser</button>
    </div>

    <p v-if="failed && !st" class="empty">Les statistiques ne sont pas disponibles pour le moment.</p>

    <template v-if="st">
      <div class="cards stats-tiles">
        <div class="card">
          <div class="muted small">Chaînes</div>
          <div class="big">{{ n(st.channels) }}</div>
          <div class="muted small">{{ n(st.channel_names) }} nom(s) · {{ n(st.channels_enabled) }} publiée(s)</div>
          <div v-if="st.channels_nosource" class="small"><span class="badge warn">⚠ {{ n(st.channels_nosource) }} sans source active</span></div>
        </div>
        <div class="card">
          <div class="muted small">Sources des chaînes</div>
          <div class="big">{{ n(st.sources) }}</div>
          <div class="muted small">{{ n(st.sources_enabled) }} active(s) · {{ n(st.sources_tested) }} testée(s) · {{ n(st.sources_manual) }} sans playlist</div>
          <div v-if="st.sources_failing" class="small"><span class="badge warn">⚠ {{ n(st.sources_failing) }} en échec de lecture</span></div>
        </div>
        <div class="card">
          <div class="muted small">Flux des playlists</div>
          <div class="big">{{ n(st.entries) }}</div>
          <div class="muted small">{{ n(st.entries_tested) }} testé(s) ({{ pct(st.entries_tested, st.entries) }})</div>
        </div>
        <div class="card">
          <div class="muted small">Playlists et portails</div>
          <div class="big">{{ n(st.playlists + st.portals) }}</div>
          <div class="muted small">{{ n(st.playlists) }} M3U · {{ n(st.portals) }} Stalker</div>
          <div v-if="st.playlist_errors" class="small"><span class="badge bad">✕ {{ n(st.playlist_errors) }} en erreur</span></div>
        </div>
        <div class="card">
          <div class="muted small">Guide TV</div>
          <div class="big">{{ n(st.guide_programmes) }}</div>
          <div class="muted small">programmes · {{ n(st.guides) }} guide(s) · {{ n(st.guide_channels) }} chaînes décrites</div>
          <div class="muted small">{{ n(st.channels_guide) }} chaîne(s) avec programmes ({{ pct(st.channels_guide, st.channels) }})</div>
        </div>
        <div class="card">
          <div class="muted small">En ce moment</div>
          <div class="big">{{ n(st.viewers) }}</div>
          <div class="muted small">spectateur(s) · {{ n(st.active_streams) }} chaîne(s) en lecture · {{ n(st.switches) }} bascule(s)</div>
          <div class="muted small">Serveur démarré depuis {{ since(st.started_at) }}</div>
        </div>
        <div class="card">
          <div class="muted small">Base de données</div>
          <div class="big">{{ size(st.db_bytes) }}</div>
          <div class="muted small">{{ n(st.tests_kept) }} résultats de test gardés<template v-if="st.db_free > st.db_bytes / 10"> · {{ size(st.db_free) }} libres</template></div>
        </div>
      </div>

      <div class="stats-panels">
        <div v-for="b in status" :key="b.title" class="card stats-panel">
          <h3>{{ b.title }}</h3>
          <div class="stats-bars">
            <template v-for="r in b.rows" :key="r.key">
              <span class="stats-label"><i class="stats-dot" :class="r.key"></i>{{ r.label }}</span>
              <span class="stats-track" :title="`${r.label} : ${n(r.n)} sur ${n(b.whole)} (${r.share})`"><span class="stats-fill" :class="r.key" :style="{ width: r.width + '%' }"></span></span>
              <span class="stats-value">{{ n(r.n) }}</span>
              <span class="stats-share muted">{{ r.share }}</span>
            </template>
          </div>
        </div>
        <div v-for="b in breakdowns" :key="b.title" class="card stats-panel">
          <h3>{{ b.title }}</h3>
          <div class="stats-bars">
            <template v-for="r in b.rows" :key="r.label">
              <span class="stats-label ellipsis" :title="r.label">{{ r.label }}</span>
              <span class="stats-track" :title="`${r.label} : ${n(r.n)} ${b.unit} (${r.share})`"><span class="stats-fill" :style="{ width: r.width + '%' }"></span></span>
              <span class="stats-value">{{ n(r.n) }}</span>
              <span class="stats-share muted">{{ r.share }}</span>
            </template>
          </div>
        </div>
      </div>

      <h3>Lecture · {{ st.history.window }} derniers jours</h3>
      <p class="muted small">
        Chaque connexion à une source est gardée 90 jours. Tampon de {{ n(st.buffer_seconds) }} s ·
        <template v-if="st.retest_hours">sources des chaînes retestées toutes les {{ n(st.retest_hours) }} h.</template>
        <template v-else>pas de test périodique des sources.</template>
      </p>
      <p v-if="!st.history.sources.length && !st.history.seconds" class="empty small">Rien n’a encore été lu depuis que l’historique existe.</p>
      <template v-else>
        <div class="cards stats-tiles">
          <div class="card">
            <div class="muted small">Temps de lecture</div>
            <div class="big">{{ duration(st.history.seconds) }}</div>
            <div class="muted small">toutes chaînes confondues</div>
          </div>
          <div class="card">
            <div class="muted small">Blocages en cours de lecture</div>
            <div class="big">{{ n(st.history.stalled) }}</div>
            <div class="muted small">source remplacée parce qu’elle n’envoyait plus rien</div>
          </div>
          <div class="card">
            <div class="muted small">Sources restées muettes</div>
            <div class="big">{{ n(st.history.failed) }}</div>
            <div class="muted small">connexions qui n’ont rien donné</div>
          </div>
        </div>

        <div class="stats-panels">
          <div class="card stats-panel">
            <h3>Temps de lecture par jour</h3>
            <div class="stats-columns">
              <div v-for="d in days" :key="d.key" class="stats-col" :title="`${d.long} : ${duration(d.seconds)} de lecture, ${d.stalled} blocage(s), ${d.failed} source(s) muette(s)`">
                <span class="stats-col-value">{{ d.seconds ? duration(d.seconds) : '' }}</span>
                <span class="stats-col-bar"><span :style="{ height: d.height + '%' }"></span></span>
                <span class="stats-col-label muted">{{ d.label }}</span>
              </div>
            </div>
          </div>
          <div v-if="st.history.channels.length" class="card stats-panel">
            <h3>Chaînes les plus regardées</h3>
            <div class="stats-bars">
              <template v-for="c in st.history.channels" :key="c.channel">
                <span class="stats-label ellipsis" :title="c.channel">{{ c.channel }}</span>
                <span class="stats-track" :title="`${c.channel} : ${duration(c.seconds)}, ${c.stalled} blocage(s), ${c.failed} source(s) muette(s)`"><span class="stats-fill" :style="{ width: (c.seconds / Math.max(1, st.history.channels[0].seconds)) * 100 + '%' }"></span></span>
                <span class="stats-value">{{ duration(c.seconds) }}</span>
                <span class="stats-share muted">{{ pct(c.seconds, st.history.seconds) }}</span>
              </template>
            </div>
          </div>
        </div>

        <template v-if="st.history.sources.length">
          <h3>Tenue des sources en lecture</h3>
          <p class="muted small">Les moins fiables d’abord. Une fin de connexion par la source est courante et se rattrape le plus souvent sans coupure.</p>
          <table class="table">
            <thead>
              <tr>
                <th>Chaîne</th>
                <th>Source</th>
                <th>Playlist</th>
                <th class="num">Temps de lecture</th>
                <th class="num">Connexions</th>
                <th class="num">Blocages</th>
                <th class="num">Muette</th>
                <th class="num">Fins de connexion</th>
                <th>Dernière lecture</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="s in st.history.sources" :key="s.source_id" :class="{ off: !s.exists }">
                <td>{{ s.channel }}</td>
                <td>{{ s.source }} <span v-if="!s.exists" class="muted small">(retirée)</span></td>
                <td>{{ s.playlist || '—' }}</td>
                <td class="num">{{ duration(s.seconds) }}</td>
                <td class="num">{{ n(s.sessions) }}</td>
                <td class="num"><span v-if="s.stalled" class="badge warn">⚠ {{ n(s.stalled) }}</span><template v-else>0</template></td>
                <td class="num"><span v-if="s.failed" class="badge bad">✕ {{ n(s.failed) }}</span><template v-else>0</template></td>
                <td class="num">{{ n(s.ended) }}</td>
                <td>{{ when(s.last_at) }}</td>
              </tr>
            </tbody>
          </table>
        </template>
      </template>

      <template v-if="st.top_playlists.length">
        <h3>Playlists et portails les plus fournis</h3>
        <p v-if="st.playlists + st.portals > st.top_playlists.length" class="muted small">Les {{ st.top_playlists.length }} premiers sur {{ n(st.playlists + st.portals) }}.</p>
        <table class="table">
          <thead>
            <tr>
              <th>Nom</th>
              <th>Type</th>
              <th class="num">Flux</th>
              <th class="num">Sources de chaînes</th>
              <th class="num">Bons</th>
              <th class="num">Moyens</th>
              <th class="num">Mauvais</th>
              <th class="num">Hors service</th>
              <th>État</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in st.top_playlists" :key="p.id">
              <td>
                <RouterLink :to="{ name: p.kind === 'stalker' ? 'stalker-browse' : 'playlists-browse', params: { id: p.id } }">{{ p.name }}</RouterLink>
              </td>
              <td>{{ p.kind === 'stalker' ? 'Stalker' : 'M3U' }}</td>
              <td class="num">{{ n(p.entries) }}</td>
              <td class="num">{{ n(p.sources) }}</td>
              <td class="num">{{ n(p.good) }}</td>
              <td class="num">{{ n(p.fair) }}</td>
              <td class="num">{{ n(p.poor) }}</td>
              <td class="num">{{ n(p.dead) }}</td>
              <td>
                <span v-if="p.last_error" class="badge bad" :title="p.last_error">✕ En erreur</span>
                <span v-else class="badge ok">✓ À jour</span>
              </td>
            </tr>
          </tbody>
        </table>
      </template>
    </template>
  </section>
</template>
