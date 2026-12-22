<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api, attempt, notify } from '../api.js'

const KINDS = [
  { id: '', label: 'Tout' },
  { id: 'access', label: 'Accès' },
  { id: 'stream', label: 'Flux' },
  { id: 'system', label: 'Système' },
]
const KIND_LABELS = { access: 'Accès', stream: 'Flux', system: 'Système' }
const LEVELS = { info: { label: 'Info', badge: '' }, warn: { label: 'Alerte', badge: 'warn' }, error: { label: 'Erreur', badge: 'bad' } }
const MAX_SHOWN = 5000 // older lines are dropped from the screen while it follows the journal

const filter = reactive({ kind: '', level: '', q: '' })
const events = ref([])
const more = ref(false)
const days = ref(0)
const loaded = ref(false)
const live = ref(true)
const open = reactive(new Set()) // ids of the events whose detail is shown
let timer = null
let debounce = null
let generation = 0 // answers to a previous filter are ignored

function query(extra) {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries({ ...filter, ...extra })) if (v) p.set(k, v)
  return `/api/journal?${p}`
}

/** Reads the journal again from its most recent line. */
async function load() {
  const mine = ++generation
  const res = await attempt(() => api.get(query()))
  if (!res || mine !== generation) return
  events.value = res.events
  more.value = res.more
  days.value = res.days
  loaded.value = true
  open.clear()
}

/** Adds what was recorded since the last line shown. */
async function follow() {
  if (!live.value || !loaded.value || document.hidden) return
  const mine = generation
  try {
    const res = await api.get(query({ after: events.value[0]?.id || 0 }))
    if (mine !== generation || !res.events.length) return
    events.value = [...res.events, ...events.value].slice(0, MAX_SHOWN)
  } catch {
    /* transient: the next round catches up */
  }
}

async function older() {
  const last = events.value[events.value.length - 1]
  if (!last) return
  const mine = generation
  const res = await attempt(() => api.get(query({ before: last.id })))
  if (!res || mine !== generation) return
  events.value = [...events.value, ...res.events]
  more.value = res.more
}

async function clear() {
  if (!confirm('Vider tout le journal ? Les événements enregistrés seront effacés.')) return
  if ((await attempt(() => api.del('/api/journal'))) === undefined) return
  notify('Journal vidé')
  load()
}

watch(() => [filter.kind, filter.level], load)
watch(
  () => filter.q,
  () => {
    clearTimeout(debounce)
    debounce = setTimeout(load, 300)
  },
)

onMounted(() => {
  load()
  timer = setInterval(follow, 3000)
})
onBeforeUnmount(() => {
  clearInterval(timer)
  clearTimeout(debounce)
})

function toggle(e) {
  if (!e.detail) return
  if (open.has(e.id)) open.delete(e.id)
  else open.add(e.id)
}

const today = new Date().toDateString()
function when(ms) {
  const d = new Date(ms)
  const time = d.toLocaleTimeString('fr-FR')
  return d.toDateString() === today ? time : `${d.toLocaleDateString('fr-FR', { day: '2-digit', month: '2-digit' })} ${time}`
}
const full = (ms) => new Date(ms).toLocaleString('fr-FR', { dateStyle: 'full', timeStyle: 'medium' })

const filtered = computed(() => filter.kind || filter.level || filter.q)

/** The lines shown, as text: what one pastes in a bug report. */
async function copy() {
  const text = events.value
    .map((e) => `${new Date(e.at).toISOString()} ${e.level.toUpperCase()} [${e.kind}]${e.channel ? ` ${e.channel} —` : ''} ${e.message}${e.detail ? `\n${e.detail.trimEnd()}` : ''}`)
    .join('\n')
  try {
    await navigator.clipboard.writeText(text)
    notify(`${events.value.length.toLocaleString('fr-FR')} ligne(s) copiée(s)`)
  } catch {
    notify('Copie impossible dans ce navigateur', 'error')
  }
}
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Journal</h1>
      <span class="muted">
        Accès aux chaînes, vie des flux (sources, bascules, tampon) et erreurs du serveur.
        <template v-if="days">Conservé {{ days }} jours.</template>
      </span>
    </div>

    <div class="logs-bar">
      <div class="logs-kinds" role="group" aria-label="Type d’événement">
        <button v-for="k in KINDS" :key="k.id" class="btn" :class="{ primary: filter.kind === k.id }" :aria-pressed="filter.kind === k.id" @click="filter.kind = k.id">
          {{ k.label }}
        </button>
      </div>
      <select v-model="filter.level" aria-label="Niveau">
        <option value="">Tous les niveaux</option>
        <option value="warn">Alertes et erreurs</option>
        <option value="error">Erreurs seulement</option>
      </select>
      <input v-model.trim="filter.q" type="search" placeholder="Chaîne, adresse, texte…" aria-label="Chercher dans le journal" />
      <span class="spacer"></span>
      <label class="check" title="Ajoute les nouveaux événements toutes les 3 secondes">
        <input v-model="live" type="checkbox" /> Suivre en direct
      </label>
      <button class="btn" :disabled="!events.length" @click="copy">Copier</button>
      <button class="btn danger" @click="clear">Vider</button>
    </div>

    <p v-if="loaded && !events.length" class="empty">
      {{ filtered ? 'Aucun événement ne correspond à ces filtres.' : 'Le journal est vide.' }}
    </p>

    <table v-if="events.length" class="table logs">
      <thead>
        <tr>
          <th>Heure</th>
          <th>Niveau</th>
          <th>Type</th>
          <th>Chaîne</th>
          <th>Événement</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="e in events" :key="e.id" :class="[e.level, { expandable: e.detail }]" @click="toggle(e)">
          <td class="logs-time" :title="full(e.at)">{{ when(e.at) }}</td>
          <td><span class="badge" :class="LEVELS[e.level]?.badge">{{ LEVELS[e.level]?.label || e.level }}</span></td>
          <td class="muted">{{ KIND_LABELS[e.kind] || e.kind }}</td>
          <td>
            <a v-if="e.channel" href="#" title="N’afficher que cette chaîne" @click.prevent.stop="filter.q = e.channel">{{ e.channel }}</a>
          </td>
          <td class="logs-message">
            {{ e.message }}
            <button v-if="e.detail" class="btn ghost logs-toggle" :aria-expanded="open.has(e.id)" @click.stop="toggle(e)">
              {{ open.has(e.id) ? 'Masquer le détail' : 'Détail' }}
            </button>
            <pre v-if="open.has(e.id)" @click.stop>{{ e.detail }}</pre>
          </td>
        </tr>
      </tbody>
    </table>

    <div v-if="more" class="pager">
      <button class="btn" @click="older">Afficher les événements plus anciens</button>
    </div>
  </section>
</template>
