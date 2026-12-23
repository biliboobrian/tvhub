import { createRouter, createWebHistory } from 'vue-router'
import ChannelsView from './components/ChannelsView.vue'
import PlaylistsView from './components/PlaylistsView.vue'
import StatusView from './components/StatusView.vue'
import EpgView from './components/EpgView.vue'
import ImportView from './components/ImportView.vue'
import EntryBrowser from './components/EntryBrowser.vue'
import ScrapeView from './components/ScrapeView.vue'
import WatchesView from './components/WatchesView.vue'
import StatsView from './components/StatsView.vue'
import LogsView from './components/LogsView.vue'

// Every screen has its address, so it can be bookmarked, reloaded and left
// with the back button. `meta.tab` names the tab a route belongs to: the
// routes of one tab share the same view, which is kept while moving between
// them.
const id = (route) => Number(route.params.id)

/** The list of playlists (or portals), its form and the streams of one of them. */
const playlistRoutes = (tab, path, kind) => [
  { path, name: tab, component: PlaylistsView, meta: { tab }, props: { kind } },
  { path: `${path}/ajouter`, name: `${tab}-add`, component: PlaylistsView, meta: { tab }, props: { kind, action: 'add' } },
  { path: `${path}/:id(\\d+)`, name: `${tab}-browse`, component: PlaylistsView, meta: { tab }, props: (r) => ({ kind, id: id(r) }) },
  { path: `${path}/:id(\\d+)/modifier`, name: `${tab}-edit`, component: PlaylistsView, meta: { tab }, props: (r) => ({ kind, id: id(r), action: 'edit' }) },
]

export const tabs = [
  { id: 'channels', label: 'Chaînes' },
  { id: 'playlists', label: 'Playlists M3U' },
  { id: 'stalker', label: 'Stalker' },
  { id: 'scrape', label: 'Scraper' },
  { id: 'watches', label: 'Pages surveillées' },
  { id: 'search', label: 'Recherche' },
  { id: 'import', label: 'Import général' },
  { id: 'epg', label: 'Guide TV' },
  { id: 'status', label: 'Flux actifs' },
  { id: 'stats', label: 'Statistiques' },
  { id: 'logs', label: 'Journal' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', redirect: { name: 'channels' } },
    { path: '/chaines', name: 'channels', component: ChannelsView, meta: { tab: 'channels' } },
    { path: '/chaines/nouvelle', name: 'channel-new', component: ChannelsView, meta: { tab: 'channels' }, props: { edit: null } },
    { path: '/chaines/:id(\\d+)', name: 'channel-edit', component: ChannelsView, meta: { tab: 'channels' }, props: (r) => ({ edit: id(r) }) },
    ...playlistRoutes('playlists', '/playlists', 'm3u'),
    ...playlistRoutes('stalker', '/stalker', 'stalker'),
    { path: '/scraper', name: 'scrape', component: ScrapeView, meta: { tab: 'scrape' } },
    { path: '/surveillance', name: 'watches', component: WatchesView, meta: { tab: 'watches' } },
    { path: '/recherche', name: 'search', component: EntryBrowser, meta: { tab: 'search' } },
    { path: '/import', name: 'import', component: ImportView, meta: { tab: 'import' } },
    { path: '/guide', name: 'epg', component: EpgView, meta: { tab: 'epg' } },
    { path: '/flux', name: 'status', component: StatusView, meta: { tab: 'status' } },
    { path: '/statistiques', name: 'stats', component: StatsView, meta: { tab: 'stats' } },
    { path: '/journal', name: 'logs', component: LogsView, meta: { tab: 'logs' } },
    { path: '/:rest(.*)*', redirect: { name: 'channels' } },
  ],
})

const titles = Object.fromEntries(tabs.map((t) => [t.id, t.label]))
router.afterEach((to) => {
  document.title = titles[to.meta.tab] ? `${titles[to.meta.tab]} · tvhub` : 'tvhub'
})
