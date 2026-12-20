<script setup>
import { onMounted, reactive, ref, watch } from 'vue'
import { api, attempt, notify } from '../api.js'
import { BITRATES, CODECS, FRAME_RATES, LANGS, QUALITIES, VERDICTS, bitrateLabel, summary, when } from '../tests.js'

const props = defineProps({ channelId: { type: Number, default: null } })
const emit = defineEmits(['close', 'created'])

const id = ref(props.channelId)
const form = reactive({ name: '', position: 0, logo: '', group: '', tvg_id: '', enabled: true, quality: '', codec: '', fps: 0, bitrate: '', lang: '' })
const sources = ref([])
const added = reactive({ label: '', url: '' })
const saving = ref(false)
// Picker of the guide channel: a search in every guide, by name or id.
const guide = reactive({ open: false, q: '', list: [], loading: false })
let guideSearch = null

function searchGuide() {
  clearTimeout(guideSearch)
  guide.loading = true
  guideSearch = setTimeout(async () => {
    const q = guide.q.trim()
    try {
      const list = await api.get(`/api/epg/channels?q=${encodeURIComponent(q)}`)
      if (q === guide.q.trim()) guide.list = list
    } catch {
      guide.list = []
    }
    guide.loading = false
  }, 200)
}

function openGuide() {
  guide.open = !guide.open
  if (!guide.open) return
  guide.q = form.name
  searchGuide()
}

function pickGuide(id) {
  form.tvg_id = id
  guide.open = false
}

function apply(channel) {
  id.value = channel.id
  Object.assign(form, {
    name: channel.name, position: channel.position, logo: channel.logo,
    group: channel.group, tvg_id: channel.tvg_id, enabled: channel.enabled,
    quality: channel.quality, codec: channel.codec, fps: channel.fps, bitrate: channel.bitrate, lang: channel.lang,
  })
  sources.value = channel.sources.map((s) => ({ ...s }))
}

async function open() {
  if (id.value == null) return
  const channel = await attempt(() => api.get(`/api/channels/${id.value}`))
  if (channel) apply(channel)
  else emit('close')
}
onMounted(open)
// The address may name another channel while the editor is open.
watch(() => props.channelId, (now) => {
  if (now == null || now === id.value) return
  id.value = now
  open()
})

async function save() {
  saving.value = true
  const body = { ...form, position: Number(form.position) || 0, fps: Number(form.fps) || 0 }
  const creating = id.value == null
  const channel = await attempt(() => (creating ? api.post('/api/channels', body) : api.put(`/api/channels/${id.value}`, body)))
  saving.value = false
  if (!channel) return
  apply(channel)
  if (creating) emit('created', channel.id) // the address now names the channel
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
  <div class="backdrop">
    <div class="modal wide" role="dialog" aria-modal="true">
      <div class="modal-head">
        <h2>{{ id == null ? 'Nouvelle chaîne' : 'Modifier la chaîne' }}</h2>
        <button class="btn ghost" @click="emit('close')">Fermer</button>
      </div>

      <form class="grid" @submit.prevent="save">
        <label class="span2">Nom <input v-model.trim="form.name" required autofocus /></label>
        <label title="Place de ce nom de chaîne dans la liste, partagée par toutes les chaînes du même nom. Le numéro à quatre chiffres en découle : il ne compte que les chaînes publiées dans le M3U.">Rang dans la liste <input v-model="form.position" type="number" min="0" placeholder="en dernier" /></label>
        <label>Groupe <input v-model.trim="form.group" /></label>
        <label class="span2">Logo (URL) — laissé vide, il est repris du guide TV <input v-model.trim="form.logo" type="url" placeholder="https://…" /></label>
        <div class="span2 guide-id">
          <label for="tvg-id">Identifiant du guide TV (tvg-id) — rempli automatiquement quand le nom est reconnu</label>
          <div class="row">
            <input id="tvg-id" v-model.trim="form.tvg_id" placeholder="Aucun guide associé" />
            <button type="button" class="btn" :class="{ primary: guide.open }" @click="openGuide">{{ guide.open ? 'Fermer la liste' : 'Choisir dans les guides…' }}</button>
            <button v-if="form.tvg_id" type="button" class="btn ghost" title="Ne plus associer cette chaîne à un guide" @click="form.tvg_id = ''">Aucun</button>
          </div>
          <div v-if="guide.open" class="guide-picker">
            <input v-model="guide.q" type="search" placeholder="Nom ou identifiant de la chaîne dans les guides" aria-label="Chercher dans les guides" autofocus @input="searchGuide" @keydown.enter.prevent />
            <ul v-if="guide.list.length">
              <li v-for="g in guide.list" :key="g.id">
                <button type="button" :class="{ current: g.id === form.tvg_id }" @click="pickGuide(g.id)">
                  <strong>{{ g.name }}</strong>
                  <span class="mono muted">{{ g.id }}</span>
                  <span class="badge" :class="g.programmes > 0 ? 'ok' : ''" :title="g.programmes > 0 ? 'Programmes que le guide donne pour cette chaîne' : g.programmes === 0 ? 'Le guide connaît cette chaîne mais n’a aucun programme pour elle' : 'Pas encore compté : le guide est en cours de lecture'">{{ g.programmes > 0 ? `${g.programmes} programmes` : g.programmes === 0 ? 'aucun programme' : 'non compté' }}</span>
                  <span class="muted small guides" :title="g.guides">{{ g.guides.split(',').length > 1 ? `${g.guides.split(',').length} guides` : g.guides }}</span>
                </button>
              </li>
            </ul>
            <p v-else class="muted small">{{ guide.loading ? 'Recherche…' : 'Aucune chaîne de ce nom dans vos guides. Ajoutez le guide du pays dans l’onglet Guide TV.' }}</p>
            <p class="muted small">Enregistrez la chaîne pour appliquer le choix.</p>
          </div>
        </div>
        <label>
          Format
          <select v-model="form.quality">
            <option value="">Automatique (au premier test d’une source)</option>
            <option v-for="q in QUALITIES" :key="q" :value="q">{{ q }}</option>
          </select>
        </label>
        <label>
          Codec
          <select v-model="form.codec" :disabled="!form.quality">
            <option v-if="!form.quality" value="">—</option>
            <option v-for="c in CODECS" :key="c" :value="c">{{ c.toUpperCase() }}</option>
          </select>
        </label>
        <label>
          Images par seconde
          <select v-model.number="form.fps" :disabled="!form.quality">
            <option :value="0">—</option>
            <option v-for="f in FRAME_RATES" :key="f" :value="f">{{ f }} i/s</option>
            <option v-if="form.fps && !FRAME_RATES.includes(form.fps)" :value="form.fps">{{ form.fps }} i/s</option>
          </select>
        </label>
        <label>
          Débit
          <select v-model="form.bitrate" :disabled="!form.quality">
            <option value="">—</option>
            <option v-for="b in BITRATES" :key="b" :value="b">{{ bitrateLabel(b) }}</option>
          </select>
        </label>
        <label class="span2">
          Langue
          <select v-model="form.lang" :disabled="!form.quality">
            <option value="">Inconnue</option>
            <option v-for="(label, code) in LANGS" :key="code" :value="code">{{ code }} · {{ label }}</option>
            <option v-if="form.lang && !LANGS[form.lang]" :value="form.lang">{{ form.lang }}</option>
          </select>
        </label>
        <p class="muted small span2">
          Le nom reste épuré (« TF1 ») : ce sont ces caractéristiques qui distinguent deux chaînes de même nom. Une chaîne ne contient que des flux qui les ont toutes ; un flux qui diffère va dans la chaîne du même nom qui lui correspond, créée au besoin. En « Automatique », elles sont fixées au premier test d’une source.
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
            <span v-else-if="s.differs" class="warn-text">Caractéristiques différentes ({{ s.profile }}) : changera de chaîne à son prochain test</span>
          </template>
          <span v-else class="muted">Jamais testée</span>
          <span v-if="s.fails" class="badge warn" title="La source n’a rien envoyé quand elle a été lue, alors qu’une autre source de la chaîne fonctionnait. Elle est passée en fin de liste ; au-delà de 3 échecs de suite, elle est retirée. Le compteur repart de zéro dès qu’elle rejoue.">{{ s.fails }} échec{{ s.fails > 1 ? 's' : '' }} de lecture sur 3</span>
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
