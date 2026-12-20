<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, attempt, channelStreamUrl, notify, play, ui } from '../api.js'
import ChannelEditor from './ChannelEditor.vue'
import { profileLabel, profileParts, stability, stabilityDetail, when } from '../tests.js'

// The editor follows the address: undefined = closed, null = new channel,
// a number = the channel being edited.
const props = defineProps({ edit: { type: null, default: undefined } })
const route = useRoute()
const router = useRouter()

const channels = ref([])
const loaded = ref(false)
const filter = ref(String(route.query.q || ''))
const editing = computed(() => props.edit)

// The filter is part of the address, and stays there while the editor opens.
watch(filter, (q) => {
  if (q !== String(route.query.q || '')) router.replace({ query: q ? { q } : {} })
})
watch(() => route.query.q, (q) => (filter.value = String(q || '')))

function openEditor(id) {
  router.push(id == null ? { name: 'channel-new', query: route.query } : { name: 'channel-edit', params: { id }, query: route.query })
}
const guide = ref({}) // channel id -> [programme on air, next one]
let guideTimer = null

async function loadGuide() {
  try {
    guide.value = await api.get('/api/epg/now')
  } catch {
    /* the guide is optional */
  }
}

const hour = (ts) => new Date(ts * 1000).toLocaleTimeString('fr-FR', { hour: '2-digit', minute: '2-digit' })

function progress(p) {
  const now = Date.now() / 1000
  return Math.min(100, Math.max(0, ((now - p.start) / (p.stop - p.start)) * 100))
}

/** The programme on air (if it has started) and the one after it. */
function onAir(c) {
  const list = guide.value[c.id] || []
  const now = Date.now() / 1000
  const current = list.find((p) => p.start <= now && p.stop > now)
  return { current, next: list.find((p) => p.start > now) }
}

const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  if (!q) return channels.value
  return channels.value.filter((c) => c.name.toLowerCase().includes(q) || c.group.toLowerCase().includes(q) || profileLabel(c).toLowerCase().includes(q))
})

/** The channels shown, gathered by name: the server sends them in that order. */
const groups = computed(() => {
  const out = []
  for (const c of shown.value) {
    const key = c.name.trim().toLowerCase()
    const last = out[out.length - 1]
    if (last && last.key === key) last.channels.push(c)
    else out.push({ key, channels: [c] })
  }
  return out
})

/** The three digits shared by the published channels of a name. */
function groupNumber(g) {
  const n = g.channels.find((c) => c.number)?.number
  return n ? Math.floor(n / 10) : null
}

/** Channel id -> stability of its playable sources. */
const stab = computed(() => Object.fromEntries(channels.value.map((c) => [c.id, stability(c.sources)])))

/** How many channels are in each state. */
const overview = computed(() => {
  const n = { ok: 0, warn: 0, bad: 0, '': 0 }
  for (const st of Object.values(stab.value)) n[st.level]++
  return n
})

function stabTitle(st) {
  const lines = []
  if (st.first === 'stable') lines.push('La source prioritaire est stable.')
  else if (st.first === 'unstable') lines.push('La source prioritaire est instable.')
  else if (st.first === 'dead') lines.push('La source prioritaire ne répondait pas au dernier test.')
  else if (st.first === 'untested') lines.push('La source prioritaire n’a pas été testée.')
  if (st.stalls) lines.push(`${st.stalls} blocage(s) relevé(s) pendant les tests.`)
  if (st.cuts) lines.push(`${st.cuts} source(s) coupée(s) par le fournisseur pendant le test.`)
  if (st.last) lines.push(`Dernier test : ${when(st.last)}.`)
  return lines.join('\n')
}

async function load() {
  const list = await attempt(() => api.get('/api/channels'))
  if (list) channels.value = list
  loaded.value = true
  loadGuide()
}

async function toggle(c) {
  const updated = await attempt(() => api.put(`/api/channels/${c.id}`, { ...c, enabled: !c.enabled }))
  if (updated) load() // the numbers of the others follow
}

async function remove(c) {
  if (!confirm(`Supprimer la chaîne « ${c.name} » et ses ${c.sources.length} source(s) ?`)) return
  const ok = await attempt(async () => {
    await api.del(`/api/channels/${c.id}`)
    return true
  })
  if (ok) {
    notify('Chaîne supprimée')
    load()
  }
}

// ---------------------------------------------------------------- selection

const selected = reactive(new Set()) // channel ids, kept across filters
const deleting = ref(false)
const allShownSelected = computed(() => shown.value.length > 0 && shown.value.every((c) => selected.has(c.id)))
const someShownSelected = computed(() => shown.value.some((c) => selected.has(c.id)))

function toggleSelect(c) {
  selected.has(c.id) ? selected.delete(c.id) : selected.add(c.id)
}

function toggleShown() {
  const all = allShownSelected.value
  for (const c of shown.value) all ? selected.delete(c.id) : selected.add(c.id)
}

// A channel deleted elsewhere (or merged by a test) leaves the selection.
watch(channels, (list) => {
  const ids = new Set(list.map((c) => c.id))
  for (const id of [...selected]) if (!ids.has(id)) selected.delete(id)
})

async function removeSelected() {
  const picked = channels.value.filter((c) => selected.has(c.id))
  if (!picked.length) return
  const sources = picked.reduce((n, c) => n + c.sources.length, 0)
  const names = picked.slice(0, 5).map((c) => `• ${[c.name, profileLabel(c)].filter(Boolean).join(' — ')}`).join('\n')
  const more = picked.length > 5 ? `\n… et ${picked.length - 5} autre(s)` : ''
  if (!confirm(`Supprimer ${picked.length} chaîne(s) et leurs ${sources} source(s) ?\n\n${names}${more}`)) return
  deleting.value = true
  let done = 0
  let failure = null
  for (const c of picked) {
    try {
      await api.del(`/api/channels/${c.id}`)
      selected.delete(c.id)
      done++
    } catch (err) {
      failure = err
    }
  }
  deleting.value = false
  const failed = picked.length - done
  if (failed) notify(`${done} chaîne(s) supprimée(s), ${failed} en échec : ${failure?.message || 'erreur inconnue'}`, 'error')
  else notify(done > 1 ? `${done} chaînes supprimées` : 'Chaîne supprimée')
  load()
}

// ----------------------------------------------------------------- reorder

const dragKey = ref(null) // name group being dragged
const dropAt = ref(null) // { key, after }: where it would land
const moving = ref(false)

function dragStart(ev, g) {
  dragKey.value = g.key
  ev.dataTransfer.effectAllowed = 'move'
  ev.dataTransfer.setData('text/plain', g.channels[0].name)
  const block = ev.target.closest('tbody')
  if (block) {
    const box = block.getBoundingClientRect()
    ev.dataTransfer.setDragImage(block, ev.clientX - box.left, ev.clientY - box.top)
  }
}

function dragOver(ev, g) {
  if (!dragKey.value) return
  ev.preventDefault()
  ev.dataTransfer.dropEffect = 'move'
  const box = ev.currentTarget.getBoundingClientRect()
  const after = ev.clientY > box.top + box.height / 2
  if (g.key === dragKey.value) dropAt.value = null
  else if (dropAt.value?.key !== g.key || dropAt.value.after !== after) dropAt.value = { key: g.key, after }
}

function dragEnd() {
  dragKey.value = null
  dropAt.value = null
}

/** Moves the dragged name, with all its qualities, next to the one it was dropped on. */
async function drop() {
  const key = dragKey.value
  const at = dropAt.value
  dragEnd()
  if (!key || !at || moving.value) return
  // Ranks count every name, including those a filter hides.
  const keys = []
  for (const c of channels.value) {
    const k = c.name.trim().toLowerCase()
    if (keys[keys.length - 1] !== k) keys.push(k)
  }
  const from = keys.indexOf(key)
  keys.splice(from, 1)
  const to = keys.indexOf(at.key) + (at.after ? 1 : 0)
  if (from < 0 || to === from) return
  const c = channels.value.find((x) => x.name.trim().toLowerCase() === key)
  moving.value = true
  await attempt(() => api.put(`/api/channels/${c.id}`, { ...c, position: to + 1 }))
  moving.value = false
  load() // the numbers of every name in between follow
}

const activeCount = (c) => c.sources.filter((s) => s.enabled && !s.mismatch).length

// A finished test may have created channels, added sources or locked profiles.
watch(() => ui.activityEnded, async () => {
  if (editing.value !== undefined) return
  try {
    channels.value = await api.get('/api/channels')
  } catch {
    /* transient */
  }
})

function closeEditor() {
  router.push({ name: 'channels', query: route.query })
}
// Back from the editor, by its button or by the browser: read the list again.
watch(editing, (now) => {
  if (now === undefined) load()
})

onMounted(() => {
  load()
  guideTimer = setInterval(loadGuide, 60000)
})
onBeforeUnmount(() => clearInterval(guideTimer))
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Chaînes <span class="count" v-if="channels.length">{{ channels.length }}</span></h1>
      <input v-if="channels.length" v-model="filter" type="search" placeholder="Filtrer par nom ou groupe" aria-label="Filtrer les chaînes" />
      <span class="spacer"></span>
      <button class="btn primary" @click="openEditor(null)">Nouvelle chaîne</button>
    </div>

    <p v-if="channels.length" class="muted small stab-overview">
      Stabilité des flux :
      <span class="badge ok">{{ overview.ok }} stable{{ overview.ok > 1 ? 's' : '' }}</span>
      <span class="badge warn" title="Une partie seulement des sources est stable">{{ overview.warn }} partielle{{ overview.warn > 1 ? 's' : '' }}</span>
      <span class="badge bad" title="Aucune source testée n’est stable">{{ overview.bad }} instable{{ overview.bad > 1 ? 's' : '' }}</span>
      <span class="badge">{{ overview[''] }} non testée{{ overview[''] > 1 ? 's' : '' }}</span>
    </p>

    <div v-if="loaded && !channels.length" class="empty">
      <p>Aucune chaîne pour l’instant.</p>
      <p class="muted">Ajoutez une playlist M3U, puis choisissez-y les flux à transformer en chaînes.</p>
      <button class="btn primary" @click="router.push({ name: 'playlists' })">Ajouter une playlist M3U</button>
    </div>

    <div v-if="selected.size" class="selection-bar active">
      <strong>{{ selected.size }} chaîne{{ selected.size > 1 ? 's' : '' }} sélectionnée{{ selected.size > 1 ? 's' : '' }}</strong>
      <button class="btn danger" :disabled="deleting" @click="removeSelected">
        {{ deleting ? 'Suppression…' : `Supprimer la sélection (${selected.size})` }}
      </button>
      <span class="spacer"></span>
      <button class="btn ghost" :disabled="deleting" @click="selected.clear()">Tout désélectionner</button>
    </div>

    <table v-if="channels.length" class="table">
      <thead>
        <tr>
          <th class="check"><input type="checkbox" :checked="allShownSelected" :indeterminate="someShownSelected && !allShownSelected" :aria-label="filter.trim() ? 'Sélectionner les chaînes affichées' : 'Sélectionner toutes les chaînes'" @change="toggleShown" /></th>
          <th></th>
          <th>Chaîne</th>
          <th class="num" title="Trois chiffres pour la chaîne, le quatrième pour la qualité : 1 pour la meilleure proposée. Seules les chaînes publiées dans le M3U sont numérotées.">N°</th>
          <th>Caractéristiques</th>
          <th>Groupe</th>
          <th>En ce moment</th>
          <th>Sources</th>
          <th>Stabilité</th>
          <th>Dans le M3U</th>
          <th></th>
        </tr>
      </thead>
      <tbody
        v-for="g in groups"
        :key="g.key"
        class="channel-group"
        :class="{ dragging: dragKey === g.key, 'drop-before': dropAt?.key === g.key && !dropAt.after, 'drop-after': dropAt?.key === g.key && dropAt.after }"
        @dragover="dragOver($event, g)"
        @drop.prevent="drop"
      >
        <tr v-for="(c, i) in g.channels" :key="c.id" :class="{ off: !c.enabled, selected: selected.has(c.id) }">
          <td class="check"><input type="checkbox" :checked="selected.has(c.id)" :aria-label="`Sélectionner ${[c.name, profileLabel(c)].filter(Boolean).join(' — ')}`" @change="toggleSelect(c)" /></td>
          <td v-if="i === 0" class="logo group-cell" :rowspan="g.channels.length"><img v-if="c.logo" :key="c.logo" :src="c.logo" alt="" loading="lazy" referrerpolicy="no-referrer" @error="$event.target.style.visibility = 'hidden'" /></td>
          <td v-if="i === 0" class="group-cell" :rowspan="g.channels.length">
            <span class="grip" draggable="true" title="Glisser pour déplacer cette chaîne (toutes ses qualités) dans la liste : les numéros suivent" aria-hidden="true" @dragstart="dragStart($event, g)" @dragend="dragEnd">⠿</span>
            <strong>{{ c.name }}</strong>
            <div class="muted small">
              <template v-if="groupNumber(g)">n° {{ groupNumber(g) }}</template>
              <template v-else>hors M3U</template>
              <template v-if="g.channels.length > 1"> · {{ g.channels.length }} qualités</template>
            </div>
          </td>
          <td class="num"><strong v-if="c.number">{{ c.number }}</strong><span v-else class="muted" title="Non publiée dans le M3U : pas de numéro">—</span></td>
          <td>
            <div class="small profile">
              <template v-if="c.quality">
                <span v-for="p in profileParts(c)" :key="p.key" class="badge" :title="p.title">{{ p.label }}</span>
              </template>
              <span v-else class="muted" title="Les caractéristiques seront fixées au premier test d’une de ses sources">caractéristiques non mesurées</span>
              <span v-if="c.sources.some((s) => s.mismatch)" class="error-text"> {{ c.sources.filter((s) => s.mismatch).length }} source(s) hors profil</span>
            </div>
          </td>
          <td class="muted">{{ c.group }}</td>
          <td class="onair">
            <template v-if="onAir(c).current">
              <div class="ellipsis" :title="onAir(c).current.desc || onAir(c).current.title">{{ onAir(c).current.title }}</div>
              <div class="bar" :title="`${hour(onAir(c).current.start)} – ${hour(onAir(c).current.stop)}`"><span :style="{ width: progress(onAir(c).current) + '%' }"></span></div>
            </template>
            <div v-if="onAir(c).next" class="muted small ellipsis">{{ hour(onAir(c).next.start) }} · {{ onAir(c).next.title }}</div>
            <span v-if="!onAir(c).current && !onAir(c).next" class="muted small">—</span>
          </td>
          <td>
            <span class="badge" :class="activeCount(c) ? (activeCount(c) > 1 ? 'ok' : '') : 'bad'">
              {{ activeCount(c) }} active{{ activeCount(c) > 1 ? 's' : '' }}
            </span>
            <span v-if="c.sources.length > activeCount(c)" class="muted small"> / {{ c.sources.length }}</span>
          </td>
          <td>
            <span class="badge" :class="stab[c.id].level" :title="stabTitle(stab[c.id])">{{ stab[c.id].label }}</span>
            <div class="muted small">{{ stabilityDetail(stab[c.id]) }}</div>
          </td>
          <td>
            <label class="switch">
              <input type="checkbox" :checked="c.enabled" @change="toggle(c)" :aria-label="`Publier ${c.name}`" />
              <span></span>
            </label>
          </td>
          <td class="actions">
            <button class="btn" :disabled="!c.enabled || !activeCount(c)" @click="play([c.name, profileLabel(c)].filter(Boolean).join(' — '), channelStreamUrl(c.id))">Regarder</button>
            <button class="btn" @click="openEditor(c.id)">Modifier</button>
            <button class="btn danger" @click="remove(c)">Supprimer</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-if="channels.length && !shown.length" class="empty">Aucune chaîne ne correspond à « {{ filter }} ».</p>

    <ChannelEditor v-if="editing !== undefined" :channel-id="editing" @close="closeEditor" @created="router.replace({ name: 'channel-edit', params: { id: $event }, query: route.query })" />
  </section>
</template>
