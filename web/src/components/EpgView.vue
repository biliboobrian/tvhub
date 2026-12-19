<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api, attempt, notify } from '../api.js'

import { EPG_CATALOG } from '../epgCatalog.js'

const country = ref(EPG_CATALOG[0].name)

const state = ref(null)
const busy = ref(null) // source id being refreshed, or 'add'
const form = reactive({ name: '', url: '' })
let timer = null

const sources = computed(() => state.value?.sources ?? [])
const pending = computed(() => sources.value.some((s) => !s.last_refresh && !s.last_error))
const has = (g) => sources.value.some((s) => s.url === g.url)
/** Public guides of the chosen country. */
const offered = computed(() => EPG_CATALOG.find((c) => c.name === country.value).guides)
const missing = computed(() => offered.value.filter((g) => !has(g)))

async function addAll() {
  busy.value = 'add'
  let n = 0
  for (const g of missing.value) {
    if (await attempt(() => api.post('/api/epg/sources', { name: g.name, url: g.url }))) n++
  }
  busy.value = null
  if (n) notify(`${n} guide(s) ajouté(s) : téléchargement en cours…`)
  load()
}

async function load() {
  const res = await attempt(() => api.get('/api/epg/sources'))
  if (res) state.value = res
}

async function add(name, url) {
  busy.value = 'add'
  const src = await attempt(() => api.post('/api/epg/sources', { name, url }))
  busy.value = null
  if (!src) return
  notify('Guide ajouté : téléchargement en cours…')
  Object.assign(form, { name: '', url: '' })
  load()
}

async function refresh(s) {
  busy.value = s.id
  const updated = await attempt(() => api.post(`/api/epg/sources/${s.id}/refresh`))
  busy.value = null
  if (updated) notify(`« ${s.name} » : ${updated.programme_count.toLocaleString('fr-FR')} programmes chargés`)
  load()
}

async function remove(s) {
  if (!confirm(`Supprimer le guide « ${s.name} » ?`)) return
  await attempt(() => api.del(`/api/epg/sources/${s.id}`))
  load()
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text)
    notify('URL copiée')
  } catch {
    notify('Copie impossible : sélectionnez l’URL à la main', 'error')
  }
}

const date = (ts) => (ts ? new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' }) : '—')

onMounted(() => {
  load()
  timer = setInterval(load, 5000) // downloads happen in the background
})
onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <section v-if="state">
    <div class="section-head">
      <h1>Guide TV</h1>
      <span class="muted">Les programmes sont téléchargés et associés à vos chaînes automatiquement.</span>
    </div>

    <div class="cards">
      <div class="card">
        <div class="big">{{ state.channels_with_data }} <span class="muted">/ {{ state.channels_total }}</span></div>
        <div class="muted">chaînes ont un programme</div>
        <p v-if="state.channels_total > state.channels_with_data && sources.length && !pending" class="muted small">
          Pour les autres : ouvrez la chaîne (onglet Chaînes → Modifier) et choisissez son « Identifiant du guide ».
        </p>
      </div>
      <div class="card grow">
        <div class="muted small">Guide à donner à vos lecteurs (déjà référencé dans votre M3U)</div>
        <div class="row">
          <input readonly :value="state.epg_url" aria-label="URL du guide" @focus="$event.target.select()" />
          <button class="btn" @click="copy(state.epg_url)">Copier</button>
        </div>
        <p class="muted small">
          Les lecteurs qui lisent l’en-tête du M3U (TiviMate, Kodi, VLC…) trouvent le guide tout seuls.
        </p>
      </div>
    </div>

    <h3>Sources du guide</h3>
    <p v-if="!sources.length" class="empty">
      Aucun guide pour l’instant. Ceux fournis avec vos playlists M3U sont détectés automatiquement ; sinon ajoutez-en un ci-dessous.
    </p>

    <table v-if="sources.length" class="table">
      <thead>
        <tr>
          <th>Nom</th>
          <th>Adresse</th>
          <th class="num">Chaînes décrites</th>
          <th class="num">Programmes chargés</th>
          <th>Dernière mise à jour</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="s in sources" :key="s.id">
          <td>
            <strong>{{ s.name }}</strong>
            <span v-if="s.playlist_id" class="badge">détecté</span>
            <div v-if="s.last_error" class="error-text small">Échec : {{ s.last_error }}</div>
          </td>
          <td class="ellipsis muted small" :title="s.url">{{ s.url }}</td>
          <td class="num">{{ s.channel_count.toLocaleString('fr-FR') }}</td>
          <td class="num">{{ s.programme_count.toLocaleString('fr-FR') }}</td>
          <td>
            <span v-if="!s.last_refresh && !s.last_error" class="badge warn">Téléchargement…</span>
            <template v-else>{{ date(s.last_refresh) }}</template>
          </td>
          <td class="actions">
            <button class="btn" :disabled="busy === s.id" @click="refresh(s)">
              {{ busy === s.id ? 'Téléchargement…' : 'Rafraîchir' }}
            </button>
            <button class="btn danger" @click="remove(s)">Supprimer</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-if="sources.length" class="muted small">
      Seuls les programmes de vos chaînes sont conservés. Les guides sont retéléchargés automatiquement deux fois par jour.
    </p>

    <h3>Ajouter un guide</h3>
    <div class="row wrap">
      <label class="row">
        <span class="muted">Guides publics pour</span>
        <select v-model="country" aria-label="Pays">
          <option v-for="c in EPG_CATALOG" :key="c.name">{{ c.name }}</option>
        </select>
      </label>
      <button v-for="g in offered" :key="g.url" class="btn" :disabled="busy === 'add' || has(g)" :title="g.url" @click="add(g.name, g.url)">
        {{ has(g) ? '✓' : '+' }} {{ g.name }}
      </button>
      <button v-if="missing.length > 1" class="btn primary" :disabled="busy === 'add'" @click="addAll">Tout ajouter</button>
    </div>
    <p class="muted small">
      Plusieurs guides peuvent se compléter : une chaîne absente de l’un est cherchée dans les autres. Ce sont des services communautaires gratuits, dont la couverture varie.
    </p>
    <form class="row wrap" @submit.prevent="add(form.name, form.url)">
      <input v-model.trim="form.name" placeholder="Nom (facultatif)" aria-label="Nom du guide" />
      <input v-model.trim="form.url" class="grow" type="url" required placeholder="URL d’un guide XMLTV (.xml ou .xml.gz)" aria-label="URL du guide XMLTV" />
      <button class="btn primary" :disabled="busy === 'add'">Ajouter</button>
    </form>
  </section>
</template>
