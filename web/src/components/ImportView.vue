<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api, attempt, notify, ui } from '../api.js'

defineEmits(['go-channels'])

// Every playlist and portal, seen through the channels that already exist.
const rows = ref([])
const loaded = ref(false)
const busy = ref(false)
const opts = reactive({ parallel: 3, seconds: 10, autoAdd: true, min: 'good', sort: true, create: true })
let timer = null

const n = (v) => (v || 0).toLocaleString('fr-FR')
const sum = (key) => rows.value.reduce((t, r) => t + (r[key] || 0), 0)
const running = computed(() => rows.value.filter((r) => r.job))
const toTest = computed(() => sum('untested'))
const toAdd = computed(() => sum('good') + (opts.min === 'fair' ? sum('fair') : 0))
const addOptions = () => ({ min_verdict: opts.min, sort: opts.sort, create: opts.create })

async function load() {
  try {
    rows.value = await api.get('/api/import')
  } catch {
    /* transient */
  }
  loaded.value = true
}

function describe(res) {
  const parts = []
  if (res.sources) parts.push(`${res.sources} source(s) ajoutée(s)`)
  if (res.channels) parts.push(`${res.channels} chaîne(s) complétée(s)`)
  if (res.created) parts.push(`${res.created} qualité(s) créée(s)`)
  if (res.sorted) parts.push(`${res.sorted} chaîne(s) reclassée(s)`)
  return parts.length ? parts.join(' · ') : 'Rien à importer : tout est déjà en place'
}

async function startTest() {
  const body = { parallel: Number(opts.parallel) || 3, seconds: Number(opts.seconds) || 10 }
  if (opts.autoAdd) body.auto_add = addOptions()
  busy.value = true
  const res = await attempt(() => api.post('/api/import/test', body))
  busy.value = false
  if (!res) return
  if (res.adopted) notify(`${n(res.adopted)} flux déjà testés dans une autre playlist : résultat repris`)
  notify(res.streams ? `Test de ${n(res.streams)} flux lancé sur ${res.playlists} source(s)` : 'Aucun flux à tester : tout est déjà testé', res.streams ? undefined : 'error')
  load()
}

async function cancel() {
  await attempt(() => api.del('/api/import/test'))
  load()
}

async function addNow() {
  const which = opts.min === 'fair' ? '« Bon » ou « Moyen »' : '« Bon »'
  if (!confirm(`Ajouter à vos chaînes les flux jugés ${which} de toutes les playlists et Stalker box ?`)) return
  busy.value = true
  const res = await attempt(() => api.post('/api/import/add', addOptions()))
  busy.value = false
  if (!res) return
  notify(describe(res))
  load()
}

watch(() => ui.activityEnded, load)
onMounted(() => {
  load()
  timer = setInterval(() => running.value.length && load(), 3000)
})
onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Import général</h1>
      <span class="spacer"></span>
      <button class="btn" @click="$emit('go-channels')">Voir les chaînes</button>
    </div>
    <p class="muted">
      Cherche, dans toutes vos playlists M3U et Stalker box, les flux des chaînes que vous avez déjà créées, les teste et les ajoute comme
      sources à la chaîne de mêmes caractéristiques. Aucune chaîne d’un nouveau nom n’est créée.
    </p>

    <div v-if="loaded && !rows.length" class="empty"><p>Aucune playlist ni Stalker box pour l’instant.</p></div>

    <template v-if="rows.length">
      <div class="testbar">
        <div v-if="running.length" class="summary">
          <strong>Test en cours</strong>
          <span>{{ running.length }} source(s) : {{ n(running.reduce((t, r) => t + r.job.done, 0)) }} / {{ n(running.reduce((t, r) => t + r.job.total, 0)) }} flux</span>
          <span class="muted small">Les playlists sont testées l’une après l’autre.</span>
          <span class="spacer"></span>
          <button class="btn danger" @click="cancel">Tout arrêter</button>
        </div>
        <div v-else class="summary">
          <strong>1. Tester</strong>
          <span class="muted small">Les flux déjà testés ne sont pas retestés.</span>
          <label>en parallèle <input v-model="opts.parallel" type="number" min="1" max="16" /></label>
          <label>durée par flux <input v-model="opts.seconds" type="number" min="4" max="120" /> s</label>
          <label class="check"><input v-model="opts.autoAdd" type="checkbox" /> puis importer automatiquement</label>
          <span class="spacer"></span>
          <button class="btn primary" :disabled="busy || !toTest" @click="startTest">Tester {{ n(toTest) }} flux</button>
        </div>
        <div class="summary import">
          <strong>2. Importer</strong>
          <select v-model="opts.min" aria-label="Flux à importer">
            <option value="good">flux « Bon » seulement</option>
            <option value="fair">flux « Bon » et « Moyen »</option>
          </select>
          <label class="check"><input v-model="opts.sort" type="checkbox" /> classer les sources par performance</label>
          <label class="check" title="Un flux d’une chaîne existante, mais d’une qualité que vous n’avez pas encore, crée la chaîne de même nom dans cette qualité.">
            <input v-model="opts.create" type="checkbox" /> créer les qualités manquantes
          </label>
          <span class="spacer"></span>
          <button class="btn" :class="{ primary: !toTest }" :disabled="busy || !toAdd || running.length > 0" @click="addNow">Importer les flux testés</button>
        </div>
      </div>

      <table class="table">
        <thead>
          <tr>
            <th>Source</th>
            <th>Type</th>
            <th class="num">Flux</th>
            <th class="num" title="Flux dont le nom, sans qualité ni langue, est celui d’une de vos chaînes">Flux de vos chaînes</th>
            <th class="num">Non testés</th>
            <th class="num">Bons</th>
            <th class="num">Moyens</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.id" :class="{ off: !r.known }">
            <td>
              <strong>{{ r.name }}</strong>
              <div v-if="r.job" class="small warn-text">{{ r.job.queued ? 'Test en attente' : `Test en cours : ${r.job.done} / ${r.job.total}` }}</div>
            </td>
            <td class="muted">{{ r.kind === 'stalker' ? 'Stalker' : 'M3U' }}</td>
            <td class="num">{{ n(r.entries) }}</td>
            <td class="num"><strong>{{ n(r.known) }}</strong></td>
            <td class="num">{{ n(r.untested) }}</td>
            <td class="num ok-text">{{ n(r.good) }}</td>
            <td class="num">{{ n(r.fair) }}</td>
          </tr>
        </tbody>
        <tfoot>
          <tr>
            <td colspan="2"><strong>Total</strong></td>
            <td class="num">{{ n(sum('entries')) }}</td>
            <td class="num"><strong>{{ n(sum('known')) }}</strong></td>
            <td class="num">{{ n(sum('untested')) }}</td>
            <td class="num ok-text">{{ n(sum('good')) }}</td>
            <td class="num">{{ n(sum('fair')) }}</td>
          </tr>
        </tfoot>
      </table>
    </template>
  </section>
</template>
