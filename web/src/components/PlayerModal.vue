<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import mpegts from 'mpegts.js'

const props = defineProps({ title: String, url: String })
const emit = defineEmits(['close'])

const video = ref(null)
const error = ref('')
let player = null

function onKey(e) {
  if (e.key === 'Escape') emit('close')
}

onMounted(() => {
  window.addEventListener('keydown', onKey)
  if (!mpegts.getFeatureList().mseLivePlayback) {
    error.value = 'Ce navigateur ne sait pas lire un flux MPEG-TS en direct.'
    return
  }
  player = mpegts.createPlayer(
    { type: 'mpegts', isLive: true, url: new URL(props.url, location.href).href },
    // No latency chasing: the player must show every frame it receives, in
    // order. Chasing the live edge makes it jump forward each time more than
    // a few seconds are buffered (which is the case when joining a channel).
    { enableWorker: false, liveBufferLatencyChasing: false, autoCleanupSourceBuffer: true },
  )
  player.on(mpegts.Events.ERROR, (type, detail, info) => {
    error.value =
      type === mpegts.ErrorTypes.NETWORK_ERROR
        ? `Flux indisponible : aucune source ne répond (${info?.msg || detail}).`
        : `Lecture impossible dans le navigateur (${detail}). Le codec n’est peut-être pas supporté : essayez avec VLC.`
  })
  player.attachMediaElement(video.value)
  player.load()
  player.play().catch(() => {})
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  if (player) {
    player.destroy()
    player = null
  }
})
</script>

<template>
  <div class="backdrop" @click.self="emit('close')">
    <div class="modal player" role="dialog" aria-modal="true">
      <div class="modal-head">
        <h2>{{ title }}</h2>
        <button class="btn ghost" @click="emit('close')">Fermer</button>
      </div>
      <video ref="video" controls autoplay muted playsinline></video>
      <p v-if="error" class="error-text">{{ error }}</p>
      <p v-else class="muted small">Le son est coupé au démarrage. Seuls H.264/AAC sont lus par tous les navigateurs ; VLC, Kodi, etc. lisent tout.</p>
    </div>
  </div>
</template>
