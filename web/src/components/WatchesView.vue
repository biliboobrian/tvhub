<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { api, attempt } from '../api.js'

// The pages kept from the Scraper tab: the server reads each of them again
// once a day, with the pages that follow it in its thread, and adds by
// itself the sources it had not seen yet.
const watching = ref({ watches: [], running: 0, pages: 0, tried: 0, added: 0, hours: 24 })
const loaded = ref(false)
let timer = null

/** Keeps the list fresh: closely while a page is being read, loosely otherwise. */
function follow() {
  clearTimeout(timer)
  timer = setTimeout(
    async () => {
      try {
        watching.value = await api.get('/api/scrape/watches')
      } catch {
        /* transient */
      }
      follow()
    },
    watching.value.running ? 2000 : 30000,
  )
}

function show(state) {
  if (!state) return
  watching.value = state
  follow()
}

async function unwatch(w) {
  if (!confirm(`Retirer ${w.url} des pages surveillées ?`)) return
  show(await attempt(() => api.del(`/api/scrape/watches/${w.id}`)))
}

async function checkNow(w) {
  show(await attempt(() => api.post(`/api/scrape/watches/${w.id}/check`)))
}

const when = (ts) => new Date(ts * 1000).toLocaleString('fr-FR', { dateStyle: 'short', timeStyle: 'short' })

function host(u) {
  try {
    return new URL(u).host
  } catch {
    return u
  }
}

function options(w) {
  return [
    w.username ? `compte « ${w.username} »` : 'sans compte',
    w.only_known ? 'chaînes existantes seulement' : 'tous les flux',
    w.refresh_hours ? `rafraîchi toutes les ${w.refresh_hours} h` : '',
    w.test_parallel ? `flux testés (${w.test_seconds} s)` : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

onMounted(async () => {
  show(await attempt(() => api.get('/api/scrape/watches')))
  loaded.value = true
})
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Pages surveillées</h1>
      <span class="muted">Relues toutes les {{ watching.hours }} h, avec les pages suivantes du sujet quand le forum en a ; les nouvelles sources sont ajoutées d’elles-mêmes.</span>
    </div>

    <p v-if="loaded && !watching.watches.length" class="empty">
      Aucune page surveillée. Dans l’onglet <RouterLink :to="{ name: 'scrape' }">Scraper</RouterLink>, indiquez l’adresse d’une page puis « Surveiller cette page ».
    </p>

    <table v-if="watching.watches.length" class="table">
      <thead>
        <tr>
          <th>Page</th>
          <th>Ajout</th>
          <th>Dernière lecture</th>
          <th class="num">Sources ajoutées</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="w in watching.watches" :key="w.id">
          <td>
            <strong>{{ host(w.url) }}</strong>
            <div class="ellipsis muted small scrape-url" :title="w.url">{{ w.url }}</div>
            <div v-if="w.last_page && w.last_page !== w.url" class="ellipsis muted small scrape-url" :title="w.last_page">arrivée à : {{ w.last_page }}</div>
          </td>
          <td class="small">{{ options(w) }}</td>
          <td>
            <span v-if="watching.running === w.id" class="warn-text"><span class="spinner"></span> lecture en cours… {{ watching.pages }} page(s) lue(s) · {{ watching.tried }} nouvelle(s) source(s) essayée(s) · {{ watching.added }} ajoutée(s)</span>
            <template v-else-if="w.last_check">
              {{ when(w.last_check) }}
              <div class="muted small">{{ w.last_pages }} page(s) lue(s) · {{ w.last_found }} nouvelle(s) source(s) · {{ w.last_added }} ajoutée(s)</div>
              <div v-if="w.last_error" class="error-text small">{{ w.last_error }}</div>
            </template>
            <span v-else class="muted small">dans la minute</span>
          </td>
          <td class="num">{{ w.added_total.toLocaleString('fr-FR') }}</td>
          <td class="actions">
            <RouterLink class="btn" :to="{ name: 'scrape', query: { url: w.last_page || w.url } }" title="Lire cette page dans l’onglet Scraper">Ouvrir</RouterLink>
            <button class="btn" :disabled="!!watching.running" :title="watching.running ? 'Une lecture est déjà en cours' : ''" @click="checkNow(w)">Lire maintenant</button>
            <button class="btn danger" @click="unwatch(w)">Retirer</button>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
