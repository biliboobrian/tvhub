<script setup>
import { onMounted, reactive, ref } from 'vue'
import { api, attempt, notify } from '../api.js'
import { CODECS, QUALITIES, VERDICTS, summary, when } from '../tests.js'

const props = defineProps({ channelId: { type: Number, default: null } })
const emit = defineEmits(['close'])

const id = ref(props.channelId)
const form = reactive({ name: '', number: 0, logo: '', group: '', tvg_id: '', enabled: true, quality: '', codec: '' })
const sources = ref([])
const added = reactive({ label: '', url: '' })
const saving = ref(false)
const guideChannels = ref([]) // suggestions for the guide id
let guideSearch = null

function searchGuide(q) {
  clearTimeout(guideSearch)
  guideSearch = setTimeout(async () => {
    try {
      guideChannels.value = await api.get(`/api/epg/channels?q=${encodeURIComponent(q)}`)
    } catch {
      guideChannels.value = []
    }
  }, 200)
}

function apply(channel) {
  id.value = channel.id
  Object.assign(form, {
    name: channel.name, number: channel.number, logo: channel.logo,
    group: channel.group, tvg_id: channel.tvg_id, enabled: channel.enabled,
    quality: channel.quality, codec: channel.codec,
  })
  sources.value = channel.sources.map((s) => ({ ...s }))
}

onMounted(async () => {
  if (id.value == null) return
  const channel = await attempt(() => api.get(`/api/channels/${id.value}`))
  if (channel) apply(channel)
  else emit('close')
})

async function save() {
  saving.value = true
  const body = { ...form, number: Number(form.number) || 0 }
  const creating = id.value == null
  const channel = await attempt(() => (creating ? api.post('/api/channels', body) : api.put(`/api/channels/${id.value}`, body)))
  saving.value = false
  if (!channel) return
  apply(channel)
  notify(creating ? 'Chaîne créée : ajoutez-lui des sources' : 'Chaîne enregistrée')
}

// Every source operation answers with the whole channel.
async function sourceOp(fn) {
  const channel = await attempt(fn)
  if (channel) sources.value = channel.sources.map((s) => ({ ...s }))
  return channel
}

const saveSource = (s) => sourceOp(() => api.put(`/api/sources/${s.id}`, s))

function removeSource(s) {
  if (confirm(`Retirer la source « ${s.label || s.url} » ?`)) sourceOp(() => api.del(`/api/sources/${s.id}`))
}

function move(index, delta) {
  const ids = sources.value.map((s) => s.id)
  const [moved] = ids.splice(index, 1)
  ids.splice(index + delta, 0, moved)
  sourceOp(() => api.put(`/api/channels/${id.value}/sources/order`, { ids }))
}

async function sortByPerformance() {
  if (await sourceOp(() => api.post(`/api/channels/${id.value}/sources/sort`))) notify('Sources classées par performance')
}

async function addSource() {
  const channel = await sourceOp(() => api.post(`/api/channels/${id.value}/sources`, { ...added, enabled: true }))
  if (channel) Object.assign(added, { label: '', url: '' })
}
</script>

<template>
  <div class="backdrop" @click.self="emit('close')">
    <div class="modal wide" role="dialog" aria-modal="true">
      <div class="modal-head">
        <h2>{{ id == null ? 'Nouvelle chaîne' : 'Modifier la chaîne' }}</h2>
        <button class="btn ghost" @click="emit('close')">Fermer</button>
      </div>

      <form class="grid" @submit.prevent="save">
        <label class="span2">Nom <input v-model.trim="form.name" required autofocus /></label>
        <label>Numéro <input v-model="form.number" type="number" min="0" /></label>
        <label>Groupe <input v-model.trim="form.group" /></label>
        <label class="span2">Logo (URL) <input v-model.trim="form.logo" type="url" placeholder="https://…" /></label>
        <label class="span2">
          Identifiant du guide TV (tvg-id) — rempli automatiquement quand le nom est reconnu
          <input v-model.trim="form.tvg_id" list="guide-channels" placeholder="Tapez le nom de la chaîne pour chercher dans les guides" @input="searchGuide(form.tvg_id)" @focus="searchGuide(form.tvg_id || form.name)" />
          <datalist id="guide-channels">
            <option v-for="g in guideChannels" :key="g.id" :value="g.id">{{ g.name }}</option>
          </datalist>
        </label>
        <label>
          Qualité verrouillée
          <select v-model="form.quality">
            <option value="">Automatique (au premier test d’une source)</option>
            <option v-for="q in QUALITIES" :key="q" :value="q">{{ q }}</option>
          </select>
        </label>
        <label>
          Codec verrouillé
          <select v-model="form.codec" :disabled="!form.quality">
            <option v-if="!form.quality" value="">—</option>
            <option v-for="c in CODECS" :key="c" :value="c">{{ c.toUpperCase() }}</option>
          </select>
        </label>
        <p class="muted small span2">
          Une chaîne ne mélange jamais plusieurs qualités ou codecs : seules les sources de ce profil sont lues, et le nom de la chaîne se termine par la qualité mesurée. Changer le profil renomme la chaîne.
        </p>
        <label class="check span2"><input v-model="form.enabled" type="checkbox" /> Publier cette chaîne dans le M3U</label>
        <div class="span2 right">
          <button class="btn primary" :disabled="saving">{{ id == null ? 'Créer la chaîne' : 'Enregistrer' }}</button>
        </div>
      </form>

      <template v-if="id != null">
        <div class="row">
          <h3 class="grow">Sources</h3>
          <button v-if="sources.some((s) => s.test)" class="btn" title="Les flux qui marchent du meilleur score au moins bon, puis les non testés, puis ceux hors service" @click="sortByPerformance">Classer par performance</button>
        </div>
        <p class="muted small">
          Elles sont essayées de haut en bas : si la première ne répond pas ou se coupe, la suivante prend le relais.
        </p>
        <p v-if="!sources.length" class="empty small">Aucune source : cette chaîne ne peut pas être lue.</p>

        <template v-for="(s, i) in sources" :key="s.id">
        <div class="source" :class="{ off: !s.enabled }">
          <span class="rank">{{ i + 1 }}</span>
          <input v-model.trim="s.label" class="label" placeholder="Libellé" aria-label="Libellé" @change="saveSource(s)" />
          <input v-model.trim="s.url" class="url" aria-label="URL du flux" @change="saveSource(s)" />
          <label class="switch" title="Activer / désactiver">
            <input v-model="s.enabled" type="checkbox" :aria-label="`Activer la source ${i + 1}`" @change="saveSource(s)" />
            <span></span>
          </label>
          <button class="btn icon" :disabled="i === 0" title="Monter" aria-label="Monter" @click="move(i, -1)">↑</button>
          <button class="btn icon" :disabled="i === sources.length - 1" title="Descendre" aria-label="Descendre" @click="move(i, 1)">↓</button>
          <button class="btn icon danger" title="Retirer" aria-label="Retirer" @click="removeSource(s)">✕</button>
        </div>
        <div class="source-test small">
          <template v-if="s.test">
            <span class="badge" :class="VERDICTS[s.test.verdict].css">{{ VERDICTS[s.test.verdict].label }}<template v-if="s.test.ok"> · {{ s.test.score }}</template></span>
            <span :class="s.test.ok ? 'muted' : 'error-text'">{{ summary(s.test) }}</span>
            <span class="muted">— testé le {{ when(s.tested_at) }}</span>
            <strong v-if="s.mismatch" class="error-text">Hors profil ({{ s.profile }}) : jamais lue sur cette chaîne</strong>
          </template>
          <span v-else class="muted">Jamais testée</span>
        </div>
        </template>

        <form class="source add" @submit.prevent="addSource">
          <span class="rank">+</span>
          <input v-model.trim="added.label" class="label" placeholder="Libellé" aria-label="Libellé de la nouvelle source" />
          <input v-model.trim="added.url" class="url" required placeholder="http://… (HLS, MPEG-TS, RTSP…)" aria-label="URL de la nouvelle source" />
          <button class="btn">Ajouter la source</button>
        </form>
        <p class="muted small">Pour ajouter des sources depuis un M3U : onglet « Playlists M3U » → Parcourir → « Ajouter à une chaîne ».</p>
      </template>
    </div>
  </div>
</template>
