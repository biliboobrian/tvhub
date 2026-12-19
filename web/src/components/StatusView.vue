<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { api, attempt } from '../api.js'

const hubs = ref([])
const loaded = ref(false)
const previous = new Map() // key -> { bytes, at }
let timer = null

async function refresh() {
  try {
    const list = await api.get('/api/status')
    const now = Date.now()
    for (const h of list) {
      const prev = previous.get(h.key)
      h.mbps = prev && now > prev.at ? ((h.bytes - prev.bytes) * 8) / (now - prev.at) / 1000 : null
      previous.set(h.key, { bytes: h.bytes, at: now })
    }
    hubs.value = list.sort((a, b) => a.name.localeCompare(b.name))
    loaded.value = true
  } catch {
    /* transient: keep the last known state */
  }
}

function since(ts) {
  const s = Math.max(0, Math.floor(Date.now() / 1000 - ts))
  if (s < 60) return `${s} s`
  if (s < 3600) return `${Math.floor(s / 60)} min`
  return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`
}

async function stop(h) {
  await attempt(() => api.del(`/api/status/${encodeURIComponent(h.key)}`))
  refresh()
}

onMounted(() => {
  refresh()
  timer = setInterval(refresh, 2000)
})
onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <section>
    <div class="section-head">
      <h1>Flux actifs</h1>
      <span class="muted">Une seule connexion à la source par chaîne, partagée entre tous les spectateurs. Le tampon laisse le temps de changer de source sans coupure.</span>
    </div>

    <p v-if="loaded && !hubs.length" class="empty">Aucune chaîne n’est regardée en ce moment.</p>

    <table v-if="hubs.length" class="table">
      <thead>
        <tr>
          <th>Chaîne</th>
          <th>État</th>
          <th>Source utilisée</th>
          <th>Spectateurs</th>
          <th class="num">Débit</th>
          <th class="num">Tampon</th>
          <th>Bascules</th>
          <th>Depuis</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="h in hubs" :key="h.key">
          <td>
            <strong>{{ h.name }}</strong>
            <div v-if="h.last_error" class="muted small">Dernier incident : {{ h.last_error }}</div>
          </td>
          <td>
            <span class="badge" :class="h.state === 'streaming' ? 'ok' : 'warn'">
              {{ h.state === 'streaming' ? 'En lecture' : h.state === 'reconnecting' ? 'Reconnexion…' : 'Connexion…' }}
            </span>
          </td>
          <td>{{ h.source }} <span class="muted">({{ h.source_index + 1 }}/{{ h.source_count }})</span></td>
          <td>
            {{ h.clients.length }}
            <div class="muted small">{{ h.clients.map((c) => c.remote).join(', ') }}</div>
          </td>
          <td class="num">{{ h.mbps == null ? '—' : h.mbps.toFixed(1) + ' Mb/s' }}</td>
          <td class="num">{{ (h.buffer_ms / 1000).toFixed(1) }} s</td>
          <td>
            {{ h.switches }}
            <div v-if="h.switches" class="muted small">dont {{ h.seamless }} à l’image près</div>
          </td>
          <td>{{ since(h.started_at) }}</td>
          <td class="actions"><button class="btn danger" @click="stop(h)">Couper</button></td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
