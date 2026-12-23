<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, attempt, notify, ui } from '../api.js'
import EntryBrowser from './EntryBrowser.vue'

// 'm3u' lists the M3U playlists, 'stalker' the Stalker portals: both are
// browsed, tested and imported the same way.
// The address says what is open: `id` alone browses the streams of a
// playlist, `action` opens the form ('add', or 'edit' with an id).
const props = defineProps({
  kind: { type: String, default: 'm3u' },
  id: { type: Number, default: null },
  action: { type: String, default: '' },
})
const router = useRouter()
const tab = computed(() => (props.kind === 'stalker' ? 'stalker' : 'playlists'))
const goList = () => router.push({ name: tab.value })
const stalker = computed(() => props.kind === 'stalker')
const mine = (list) => list.filter((p) => (p.kind || 'm3u') === props.kind)

const playlists = ref([])
const loaded = ref(false)

// Search by name or origin (address, MAC address): every word must be found,
// whatever the case and the accents.
const search = ref('')
const plain = (v) => (v || '').normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase()
const shown = computed(() => {
  const words = plain(search.value).split(/\s+/).filter(Boolean)
  if (!words.length) return playlists.value
  return playlists.value.filter((p) => {
    const text = plain(`${p.name} ${p.url || 'Fichier importé'} ${p.mac || ''}`)
    return words.every((w) => text.includes(w))
  })
})
const browsing = computed(() => (props.id != null && !props.action && playlists.value.find((p) => p.id === props.id)) || null)
const busy = ref(null) // id being refreshed, or 'form'
const progress = ref('') // "2 / 5" while several playlists are being added

const form = reactive({ open: false, id: null, name: '', url: '', mac: '', only_known: false, keep_vod: false, max_conns: 0, refresh_hours: 0, content: '', fileName: '', files: [], test: false, parallel: 3, seconds: 10, autoAdd: false, min: 'good', sort: true })

async function load() {
  const list = await attempt(() => api.get('/api/playlists'))
  if (list) playlists.value = mine(list)
  loaded.value = true
}

/** Background refresh: must not raise an error toast every few seconds. */
async function reload() {
  try {
    playlists.value = mine(await api.get('/api/playlists'))
  } catch {
    /* transient: keep what is shown */
  }
}

// Results come in while a test runs, and playlists refresh themselves on
// the server: keep the list current.
const timer = setInterval(() => {
  if (!browsing.value && !form.open && (ui.activity.length || ++idleTicks % 6 === 0)) reload()
}, 5000)
let idleTicks = 0
watch(() => ui.activityEnded, reload)
onBeforeUnmount(() => clearInterval(timer))

/** The test running or queued on a playlist, if any. */
const jobOf = (p) => ui.activity.find((a) => a.kind === 'test' && a.playlist_id === p.id)?.job

function openForm(p = null) {
  Object.assign(form, {
    open: true, id: p?.id ?? null, name: p?.name ?? '', url: p?.url ?? '', mac: p?.mac ?? '',
    only_known: p?.only_known ?? false, keep_vod: p?.keep_vod ?? false, max_conns: p?.max_conns ?? 0, refresh_hours: p?.refresh_hours ?? 0, content: '', fileName: '', files: [],
  })
}

const baseName = (file) => file.name.replace(/\.(m3u8?|txt)$/i, '')

async function pickFile(e) {
  form.files = [...e.target.files]
  const file = form.files[0]
  form.content = file ? await file.text() : ''
  form.fileName = file ? file.name : ''
  if (form.files.length === 1 && !form.name) form.name = baseName(file)
}

/** The URLs typed in the form: one per line when adding. */
const urls = computed(() => (form.id == null && !stalker.value ? form.url.split(/\s+/).filter(Boolean) : [form.url].filter(Boolean)))
/** How many playlists the form is about to create. */
const count = computed(() => (form.id == null ? urls.value.length + form.files.length : 1))

function nameFromUrl(u) {
  try {
    return new URL(u).hostname
  } catch {
    return u
  }
}

async function submit() {
  if (form.id != null) return save()
  if (!count.value) {
    notify(stalker.value ? 'Indiquez l’URL du portail' : 'Indiquez au moins une URL ou choisissez un fichier M3U', 'error')
    return
  }
  // One playlist per URL and per file. The name typed is used as is for a
  // single playlist, as a prefix otherwise.
  const items = [
    ...urls.value.map((url) => ({ url, label: nameFromUrl(url) })),
    ...form.files.map((file) => ({ file, label: baseName(file) })),
  ]
  const used = new Set(playlists.value.map((p) => p.name))
  const unique = (name) => {
    let n = name
    for (let i = 2; used.has(n); i++) n = `${name} (${i})`
    used.add(n)
    return n
  }
  const test = form.test ? { parallel: Number(form.parallel) || 3, seconds: Number(form.seconds) || 10 } : null
  if (test && form.autoAdd) test.auto_add = { min_verdict: form.min, sort: form.sort, create: true }

  busy.value = 'form'
  const done = []
  const failed = []
  for (const [i, it] of items.entries()) {
    progress.value = `${i + 1} / ${items.length}`
    const name = items.length === 1 ? form.name || it.label : unique(form.name ? `${form.name} – ${it.label}` : it.label)
    try {
      const body = { kind: props.kind, mac: form.mac, only_known: form.only_known, keep_vod: form.keep_vod, max_conns: Number(form.max_conns) || 0, name, url: it.url || '', refresh_hours: it.url ? Number(form.refresh_hours) || 0 : 0, content: it.file ? await it.file.text() : '' }
      if (test) body.test = test
      done.push(await api.post('/api/playlists', body))
    } catch (e) {
      failed.push(`${name} : ${e.message}`)
    }
  }
  busy.value = null
  progress.value = ''
  await load()
  if (done.length) {
    const streams = done.reduce((n, p) => n + p.entry_count, 0)
    notify(done.length === 1 ? `${stalker.value ? 'Portail ajouté' : 'Playlist importée'} : ${streams.toLocaleString('fr-FR')} flux` : `${done.length} playlists importées : ${streams.toLocaleString('fr-FR')} flux`)
  }
  for (const f of failed) notify(f, 'error')
  if (failed.length) Object.assign(form, { url: '', files: [], content: '', fileName: '' }) // keep the form open on what failed
  else if (test && done.length === 1) router.push({ name: `${tab.value}-browse`, params: { id: done[0].id } }) // show the test running
  else goList()
}

async function save() {
  busy.value = 'form'
  const body = { name: form.name, url: form.url, mac: form.mac, only_known: form.only_known, keep_vod: form.keep_vod, max_conns: Number(form.max_conns) || 0, refresh_hours: Number(form.refresh_hours) || 0, content: form.content }
  const p = await attempt(() => api.put(`/api/playlists/${form.id}`, body))
  busy.value = null
  if (!p) return
  notify(stalker.value ? 'Portail enregistré' : 'Playlist enregistrée')
  await load()
  goList()
}

async function refresh(p) {
  busy.value = p.id
  const updated = await attempt(() => api.post(`/api/playlists/${p.id}/refresh`))
  busy.value = null
  if (updated) notify(`« ${p.name} » rafraîchie : ${updated.entry_count} flux`)
  load()
}

async function remove(p) {
  if (!confirm(`Supprimer ${stalker.value ? 'le portail' : 'la playlist'} « ${p.name} » ?\nLes sources que les chaînes en ont tirées seront supprimées aussi ; les chaînes restent, même sans source.`)) return
  const ok = await attempt(async () => {
    await api.del(`/api/playlists/${p.id}`)
    return true
  })
  if (ok) load()
}

const tested = (p) => p.tests && p.tests.good + p.tests.fair + p.tests.poor + p.tests.dead > 0
/** Streams that answered at their last test. */
const working = (p) => (p.tests ? p.tests.stable + p.tests.unstable : 0)
function stableLevel(p) {
  const ratio = p.tests.stable / working(p)
  return ratio >= 0.9 ? 'ok' : ratio >= 0.6 ? 'warn' : 'bad'
}

const date = (ts) => (ts ? new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' }) : '—')

// Opens what the address names, once the playlists are known.
watch([() => props.id, () => props.action, loaded], ([id, action], old) => {
  if (!loaded.value) return
  const p = id == null ? null : playlists.value.find((x) => x.id === id)
  if (id != null && !p) {
    notify(stalker.value ? 'Ce portail n’existe pas' : 'Cette playlist n’existe pas', 'error')
    router.replace({ name: tab.value })
    return
  }
  if (action === 'add') openForm()
  else if (action === 'edit') openForm(p)
  else form.open = false
  if (id == null && old && old[0] != null && !old[1]) load() // back from the streams of a playlist
})

onMounted(load)
</script>

<template>
  <EntryBrowser v-if="browsing" :key="browsing.id" :playlist="browsing" @back="goList" />

  <section v-else-if="id == null || action">
    <div class="section-head">
      <h1>{{ stalker ? 'Portails Stalker' : 'Playlists M3U' }} <span class="count" v-if="playlists.length">{{ search.trim() ? `${shown.length} / ${playlists.length}` : playlists.length }}</span></h1>
      <span class="muted">{{ stalker ? 'Les portails Stalker (boîtiers MAG) de vos fournisseurs : on y pioche les flux qui deviennent des chaînes ou des sources.' : 'Les M3U de vos fournisseurs : on y pioche les flux qui deviennent des chaînes ou des sources.' }}</span>
      <span class="spacer"></span>
      <input v-if="playlists.length" v-model="search" type="search" :placeholder="stalker ? 'Nom, adresse ou MAC…' : 'Nom ou adresse…'" :aria-label="stalker ? 'Chercher un portail par son nom, son adresse ou son adresse MAC' : 'Chercher une playlist par son nom ou son adresse'" />
      <button class="btn primary" @click="router.push({ name: `${tab}-add` })">{{ stalker ? 'Ajouter un portail' : 'Ajouter une playlist' }}</button>
    </div>

    <p v-if="loaded && !playlists.length" class="empty">{{ stalker ? 'Aucun portail. Ajoutez-en un avec son URL et l’adresse MAC de votre abonnement.' : 'Aucune playlist. Ajoutez un M3U par URL ou depuis un fichier.' }}</p>

    <p v-if="playlists.length && !shown.length" class="empty">
      {{ stalker ? 'Aucun portail' : 'Aucune playlist' }} ne correspond à « {{ search.trim() }} ».
      <button class="btn" @click="search = ''">Effacer la recherche</button>
    </p>

    <table v-if="shown.length" class="table">
      <thead>
        <tr>
          <th>Nom</th>
          <th>Origine</th>
          <th class="num">Flux</th>
          <th title="Flux qui ne sont pas encore utilisés par une chaîne">Résultat des tests (flux restant à importer)</th>
          <th>Stabilité</th>
          <th>Dernière mise à jour</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="p in shown" :key="p.id">
          <td>
            <strong>{{ p.name }}</strong>
            <div v-if="jobOf(p)" class="small warn-text">
              {{ jobOf(p).queued ? 'Test en attente' : `Test en cours : ${jobOf(p).done} / ${jobOf(p).total}` }}
            </div>
            <div v-if="p.last_error" class="error-text small">Échec du dernier rafraîchissement : {{ p.last_error }}</div>
          </td>
          <td class="ellipsis muted" :title="p.url">
            {{ p.url || 'Fichier importé' }}
            <div v-if="p.mac" class="small">MAC {{ p.mac }}</div>
          </td>
          <td class="num">{{ p.entry_count.toLocaleString('fr-FR') }}</td>
          <td>
            <template v-if="tested(p)">
              <span v-if="p.tests.good" class="badge ok">{{ p.tests.good }} bon{{ p.tests.good > 1 ? 's' : '' }}</span>
              <span v-if="p.tests.fair" class="badge warn">{{ p.tests.fair }} moyen{{ p.tests.fair > 1 ? 's' : '' }}</span>
              <span v-if="p.tests.poor" class="badge bad">{{ p.tests.poor }} mauvais</span>
              <span v-if="p.tests.dead" class="badge bad">{{ p.tests.dead }} hors service</span>
              <div class="muted small">
                <template v-if="p.tests.untested">{{ p.tests.untested.toLocaleString('fr-FR') }} non testé{{ p.tests.untested > 1 ? 's' : '' }} · </template>dernier test : {{ date(p.tests.last_test) }}
              </div>
            </template>
            <span v-else-if="p.tests && p.tests.untested" class="muted small">Aucun flux testé</span>
            <div v-if="p.tests && p.tests.imported" class="muted small">
              {{ p.tests.imported.toLocaleString('fr-FR') }} déjà importé{{ p.tests.imported > 1 ? 's' : '' }}<template v-if="!tested(p) && !p.tests.untested"> : il ne reste rien à importer</template>
            </div>
          </td>
          <td>
            <template v-if="working(p)">
              <span class="badge" :class="stableLevel(p)" title="Part des flux qui répondent et sont restés stables pendant tout le test">{{ Math.round((p.tests.stable / working(p)) * 100) }} % stables</span>
              <div class="muted small">
                {{ p.tests.stable }} stable{{ p.tests.stable > 1 ? 's' : '' }}<template v-if="p.tests.unstable"> · {{ p.tests.unstable }} instable{{ p.tests.unstable > 1 ? 's' : '' }}</template>
              </div>
            </template>
            <span v-else class="muted small">—</span>
          </td>
          <td>
            {{ date(p.last_refresh) }}
            <div v-if="p.refresh_hours" class="muted small">auto : toutes les {{ p.refresh_hours }} h</div>
            <div v-if="p.only_known" class="muted small">chaînes existantes seulement</div>
            <div v-if="p.keep_vod" class="muted small">films et séries gardés</div>
            <div v-if="p.max_conns" class="muted small">{{ p.max_conns }} connexion{{ p.max_conns > 1 ? 's' : '' }} à la fois</div>
          </td>
          <td class="actions">
            <button class="btn primary" @click="router.push({ name: `${tab}-browse`, params: { id: p.id } })">Parcourir</button>
            <button v-if="p.url" class="btn" :disabled="busy === p.id" @click="refresh(p)">
              {{ busy === p.id ? 'Rafraîchissement…' : 'Rafraîchir' }}
            </button>
            <button class="btn" @click="router.push({ name: `${tab}-edit`, params: { id: p.id } })">Modifier</button>
            <button class="btn danger" @click="remove(p)">Supprimer</button>
          </td>
        </tr>
      </tbody>
    </table>

    <div v-if="form.open" class="backdrop">
      <div class="modal" role="dialog" aria-modal="true">
        <div class="modal-head">
          <h2 v-if="stalker">{{ form.id == null ? 'Ajouter un portail Stalker' : 'Modifier le portail' }}</h2>
          <h2 v-else>{{ form.id == null ? 'Ajouter une playlist M3U' : 'Modifier la playlist' }}</h2>
          <button type="button" class="btn ghost" @click="goList">Fermer</button>
        </div>
        <form class="grid" @submit.prevent="submit">
          <label class="span2">
            {{ count > 1 ? 'Préfixe des noms (facultatif)' : 'Nom' }}
            <input v-model.trim="form.name" :required="form.id != null" autofocus :placeholder="form.id == null ? 'Mon fournisseur (par défaut : nom du fichier ou du serveur)' : 'Mon fournisseur'" />
          </label>
          <template v-if="stalker">
            <label class="span2">URL du portail <input v-model.trim="form.url" type="url" required placeholder="http://portail.exemple:8080/c/" /></label>
            <label class="span2">
              Adresse MAC
              <input v-model.trim="form.mac" required placeholder="00:1A:79:AB:CD:EF" pattern="([0-9A-Fa-f]{2}[:\-]?){5}[0-9A-Fa-f]{2}" title="Six paires de chiffres hexadécimaux, ex. 00:1A:79:AB:CD:EF" />
            </label>
          </template>
          <label v-else-if="form.id != null" class="span2">URL du M3U <input v-model.trim="form.url" type="url" placeholder="http://…/get.php?…&type=m3u_plus" /></label>
          <label v-else class="span2">
            URL des M3U (une par ligne)
            <textarea v-model="form.url" rows="3" placeholder="http://…/get.php?…&type=m3u_plus"></textarea>
          </label>
          <label v-if="!stalker" class="span2">
            {{ form.id == null ? '… et/ou fichiers M3U (plusieurs possibles)' : 'Remplacer le contenu par un fichier M3U' }}
            <input type="file" :multiple="form.id == null" accept=".m3u,.m3u8,.txt,audio/x-mpegurl" @change="pickFile" />
          </label>
          <p v-if="count > 1" class="muted small span2">
            {{ count }} playlists seront créées, une par URL et par fichier<template v-if="form.test"> ; elles seront testées l’une après l’autre</template>.
          </p>
          <label class="span2">
            Rafraîchissement automatique (heures, 0 = manuel)
            <input v-model="form.refresh_hours" type="number" min="0" :disabled="!stalker && !urls.length" />
          </label>
          <label class="span2" title="La plupart des fournisseurs n’acceptent qu’une ou deux connexions par compte. Avec une limite, tvhub n’ouvre jamais plus de flux de cette liste à la fois : une chaîne dont la source est ainsi occupée passe directement à sa source suivante.">
            Connexions simultanées acceptées par le fournisseur (0 = pas de limite)
            <input v-model="form.max_conns" type="number" min="0" max="100" />
          </label>
          <label class="check span2" title="Un flux est gardé si son nom, débarrassé de la qualité et de la langue, est celui d’une chaîne de l’onglet Chaînes.">
            <input v-model="form.only_known" type="checkbox" /> Ne garder que les flux des chaînes déjà présentes
          </label>
          <p v-if="form.only_known" class="muted small span2">
            {{ form.id == null ? 'Les autres flux ne seront pas importés.' : 'Appliqué au prochain rafraîchissement : les autres flux seront retirés de la liste.' }}
          </p>
          <label v-if="!stalker" class="check span2" title="Les fournisseurs listent souvent bien plus de films et d’épisodes que de chaînes. tvhub ne fait que des chaînes : par défaut, ils ne sont pas enregistrés.">
            <input v-model="form.keep_vod" type="checkbox" /> Garder aussi les films et séries (VOD)
          </label>
          <p v-if="form.keep_vod && !stalker" class="muted small span2">
            La liste des flux sera bien plus longue, et les imports, tests et recherches plus lents.<template v-if="form.id != null"> Appliqué au prochain rafraîchissement.</template>
          </p>
          <template v-if="form.id == null">
            <label class="check span2"><input v-model="form.test" type="checkbox" /> Tester les flux après l’import (débit réel, qualité, stabilité)</label>
            <label v-if="form.test">Tests en parallèle <input v-model="form.parallel" type="number" min="1" max="16" /></label>
            <label v-if="form.test">Durée par flux (secondes) <input v-model="form.seconds" type="number" min="4" max="120" /></label>
            <template v-if="form.test">
              <label class="check span2"><input v-model="form.autoAdd" type="checkbox" /> Puis importer automatiquement les flux dans les chaînes correspondantes</label>
              <label v-if="form.autoAdd">Flux importés
                <select v-model="form.min">
                  <option value="good">« Bon » seulement</option>
                  <option value="fair">« Bon » et « Moyen »</option>
                </select>
              </label>
              <label v-if="form.autoAdd" class="check"><input v-model="form.sort" type="checkbox" /> Classer les sources par performance</label>
            </template>
            <p v-if="form.test" class="muted small span2">
              Chaque test ouvre une connexion chez votre fournisseur : ne dépassez pas le nombre de connexions simultanées de votre abonnement, sinon des flux sains seront notés « Hors service ». Le test tourne en arrière-plan et peut être arrêté.
            </p>
          </template>
          <p v-if="stalker" class="muted small span2">
            Le lien de lecture est redemandé au portail à chaque ouverture d’un flux (lecture, test, bascule de source) : il n’expire donc jamais côté tvhub. Le portail voit tvhub comme le boîtier de cette adresse MAC.
          </p>
          <p v-else class="muted small span2">
            Au rafraîchissement, les sources créées depuis cette playlist suivent automatiquement le changement d’URL de leur flux.
          </p>
          <div class="span2 right">
            <button class="btn primary" :disabled="busy === 'form'">
              {{ busy === 'form' ? (stalker ? 'Connexion au portail…' : `Chargement du M3U… ${progress}`) : form.id == null ? (count > 1 ? `Importer ${count} playlists` : 'Importer') : 'Enregistrer' }}
            </button>
          </div>
        </form>
      </div>
    </div>
  </section>
</template>
