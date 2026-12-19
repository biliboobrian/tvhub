# tvhub

Gestionnaire et relais de chaînes TV en direct à partir de playlists M3U.

- **Importer des M3U** (par URL ou par fichier), les parcourir, rechercher, filtrer par groupe, prévisualiser un flux.
- **Composer ses chaînes** : chaque flux d'un M3U peut devenir une chaîne, ou être ajouté comme **source** d'une chaîne existante.
- **Plusieurs sources par chaîne**, ordonnées : si la première ne répond pas, se coupe ou se fige, la suivante prend le relais.
- **Un M3U de sortie** (`/playlist.m3u`) qui liste vos chaînes, à donner à VLC, Kodi, TiviMate, Jellyfin, etc.
- **Lecture à travers un buffer partagé** : une seule connexion à la source par chaîne, quel que soit le nombre de spectateurs.
- **Test des flux** à l'import : débit réel, qualité, stabilité, verdict, et chaîne à laquelle le flux peut servir de source.
- **Guide TV automatique** : les programmes (XMLTV) sont téléchargés, associés à vos chaînes et republiés sur `/epg.xml`.
- Interface web de gestion avec lecteur intégré et suivi des flux actifs.

## Installation (Docker)

```bash
git clone <ce dépôt> tvhub && cd tvhub
docker compose up -d --build
```

L'interface est sur `http://<serveur>:8080`. La base de données est conservée dans `./data`.

Sans compose :

```bash
docker build -t tvhub .
docker run -d --name tvhub --restart unless-stopped -p 8080:8080 -v tvhub-data:/data tvhub
```

Ou avec l'image publiée sur Docker Hub (amd64 et arm64), sans cloner le dépôt :

```bash
docker run -d --name tvhub --restart unless-stopped -p 8080:8080 -v tvhub-data:/data biliboobrian/tvhub
```

## Utilisation

1. **Playlists M3U → Ajouter une playlist** : collez l'URL du M3U de votre fournisseur (ou choisissez un fichier).
2. **Parcourir** la playlist, cocher des flux, puis au choix :
   - *Créer N chaînes* : une chaîne par flux coché ;
   - *Créer 1 chaîne multi-sources* : une seule chaîne, les flux cochés sont ses sources ;
   - *Ajouter comme source* à une chaîne existante.
3. **Chaînes → Modifier** : nom, numéro, logo, groupe, ordre et activation des sources, ajout d'une source par URL.
4. Copier l'URL **M3U à donner à vos lecteurs** (en haut de l'interface) dans votre lecteur IPTV.

## Test des flux

À l'import d'une playlist (case cochée par défaut) ou à la demande depuis **Parcourir**, tvhub lit chaque flux quelques secondes avec ffmpeg, plusieurs en parallèle, et note :

| Mesure | Détail |
|---|---|
| **Débit réel** | Octets reçus rapportés à la durée de vidéo reçue (vidéo + audio). |
| **Qualité** | Résolution, codec, images/seconde. |
| **Débit / qualité** | Comparé au minimum pour une image correcte : 0,7 Mb/s en 480p, 1 en 576p, 2,2 en 720p, 4 en 1080p, 7 en 1440p, 12 en 4K (×0,6 en HEVC/AV1). « un peu faible » sous ce seuil, « trop faible » sous 60 %. |
| **Stabilité** | Instable si le flux arrive moins vite que le direct, gèle plus de 8 s, est coupé par la source, ou contient 5 erreurs ou plus (paquets corrompus, discontinuités). |
| **Verdict** | Note sur 100 : **Bon** (≥ 80), **Moyen** (≥ 55), **Mauvais**, ou **Hors service**. |

La colonne **Chaîne correspondante** indique la chaîne existante dont le flux porte le nom (« FR: TF1 FHD » → TF1) ou le même `tvg-id`. Un bouton l'y ajoute comme source.

**Import par performance** : « Importer dans les chaînes correspondantes » ajoute d'un coup les flux « Bon » (ou « Bon » et « Moyen ») de la playlist à leurs chaînes. Avec « créer les chaînes manquantes », un flux sans chaîne à son nom donne une nouvelle chaîne (les flux de même nom et de même profil y sont regroupés comme sources). Avec « classer les sources par performance », les sources de ces chaînes sont réordonnées : les flux qui marchent du meilleur score au moins bon, puis les sources jamais testées, puis celles hors service. Cet import peut être enchaîné automatiquement après le test, dès l'ajout de la playlist. Le même classement est disponible chaîne par chaîne dans l'éditeur (« Classer par performance »).

**Résultats conservés** : le dernier résultat de chaque flux est gardé en base tant que son URL ne change pas, ainsi que l'historique de ses 30 derniers tests (clic sur le verdict). Chaque source d'une chaîne garde aussi le résultat de son flux, même si la playlist d'origine est supprimée.

Réglages : nombre de tests en parallèle (3 par défaut) et durée par flux (10 s). Chaque test ouvre une connexion chez le fournisseur, qui en limite le nombre : au-delà, il coupe les flux déjà ouverts ou refuse le nouveau. tvhub s'y adapte : un flux coupé pendant que d'autres étaient testés fait baisser le parallélisme et est retesté ; un flux refusé est retesté seul, et s'il passe, le parallélisme baisse aussi. Avec un abonnement à une connexion, les tests finissent donc un par un, et rien d'autre ne doit lire ce fournisseur pendant le test. 

## Chaînes verrouillées en qualité et codec

Une chaîne ne mélange jamais plusieurs types de flux : elle a un **profil** — une qualité (`SD`, `HD`, `FHD`, `QHD`, `4K`, ou `Audio` pour une radio) et un codec vidéo (`h264`, `hevc`…) — et seules les sources de ce profil y sont lues. Un lecteur ne voit donc jamais le flux changer de nature lors d'une bascule de source.

- **Profil mesuré, pas déclaré** : il vient du test du flux (720p → `HD`, 1080p → `FHD`, 2160p → `4K`), jamais du nom donné par le fournisseur.
- **Verrouillage automatique** : une chaîne sans profil prend celui de sa première source testée. Il se change à la main dans l'éditeur de chaîne.
- **Nom selon la qualité réelle** : les marqueurs du nom (`HD`, `FHD`, `4K`, `HEVC`, `1080p`…) sont remplacés par la qualité mesurée, suivie du codec s'il n'est pas H.264 : « TF1 », « TF1 FHD », « TF1 4K HEVC ». Un flux nommé « TF1 HD » mais mesuré en 1080p donne « TF1 FHD ».
- **Une chaîne par qualité** : un flux testé ne correspond qu'à la chaîne de son profil. Si la chaîne n'existe que dans une autre qualité, tvhub propose de créer la variante (« TF1 HD » à côté de « TF1 FHD »), qui reprend logo, groupe et guide TV ; l'import par performance le fait tout seul avec l'option « créer les chaînes des qualités manquantes ».
- **Refus et mise à l'écart** : ajouter à une chaîne un flux testé d'un autre profil est refusé. Une source dont le test révèle après coup un autre profil est marquée « hors profil » et n'est plus jamais lue (elle reste visible dans l'éditeur). Une source jamais testée est acceptée, faute de mesure.

## Guide TV (programmes)

Tout est automatique :

- **Détection** : si un M3U annonce son guide (`url-tvg` / `x-tvg-url` dans l'en-tête) ou vient d'un serveur Xtream Codes (`get.php` → `xmltv.php`), le guide est ajouté tout seul. L'onglet **Guide TV** permet aussi d'ajouter n'importe quelle URL XMLTV (`.xml` ou `.xml.gz`), avec des guides publics français en un clic.
- **Association** : une chaîne est reliée au guide par son `tvg-id`. S'il est vide ou inconnu des guides, tvhub le retrouve par le nom (« FR: TF1 FHD » → `TF1.fr`). Il reste modifiable dans l'éditeur de chaîne, avec recherche dans les guides.
- **Mise à jour** : les guides sont retéléchargés toutes les 12 h. Seuls les programmes de vos chaînes sont conservés (les guides de fournisseurs décrivent parfois des dizaines de milliers de chaînes).
- **Sortie** : `/epg.xml` contient le guide de vos chaînes publiées ; il est référencé dans l'en-tête de `/playlist.m3u`, donc la plupart des lecteurs le trouvent seuls.

## Configuration

Par variables d'environnement (voir `docker-compose.yml`) :

| Variable | Défaut | Rôle |
|---|---|---|
| `PORT` | `8080` | Port d'écoute. |
| `BASE_URL` | *(déduite de la requête)* | Adresse publique écrite dans le M3U de sortie, ex. `http://192.168.1.10:8080`. À définir derrière un reverse proxy qui ne transmet pas `X-Forwarded-*`. |
| `ADMIN_USER` / `ADMIN_PASSWORD` | `admin` / *(vide)* | Si un mot de passe est défini, l'interface et l'API demandent une authentification HTTP Basic. |
| `STREAM_TOKEN` | *(vide)* | Si défini, `/playlist.m3u` et `/stream/…` exigent `?token=…` (le M3U généré l'inclut). |
| `USER_AGENT` | `VLC/3.0.20 LibVLC/3.0.20` | User-Agent envoyé aux sources (remplacé par celui du M3U quand il en précise un). |
| `BURST_MB` | `2` | Données récentes envoyées d'un coup à un spectateur qui arrive (démarrage rapide). `0` pour être au plus près du direct. |
| `CLIENT_BUFFER_MB` | `16` | Retard maximal toléré pour un spectateur lent avant qu'il soit déconnecté. |
| `IDLE_TIMEOUT_SECONDS` | `10` | Durée pendant laquelle la source reste connectée après le départ du dernier spectateur (zapping). |
| `STALL_TIMEOUT_SECONDS` | `20` | Silence maximal d'une source qui n'a encore rien envoyé avant de passer à la suivante. |
| `BUFFER_SECONDS` | `3` | Retard gardé entre la source et les spectateurs : c'est la marge qui permet de changer de source sans coupure. |
| `SWITCH_AFTER_SECONDS` | `1` | Silence à partir duquel une source en cours de lecture est considérée comme bloquée et remplacée. |
| `EPG_REFRESH_HOURS` | `12` | Intervalle de retéléchargement des guides TV. |
| `EPG_DAYS` | `7` | Nombre de jours de programmes conservés. |
| `DATA_DIR` | `/data` | Emplacement de la base SQLite. |

> Sans `ADMIN_PASSWORD`, toute personne ayant accès au port peut gérer les chaînes : à réserver à un réseau de confiance.

## Fonctionnement

```
 lecteurs (VLC, Kodi, navigateur…)          tvhub                        fournisseurs
 ───────────────────────────────    ─────────────────────────────      ──────────────
   GET /playlist.m3u            ──▶  liste des chaînes actives
   GET /stream/12.ts  ─┐
   GET /stream/12.ts  ─┼─▶ hub de la chaîne 12 ◀── ffmpeg (-c copy) ◀── source 1
   GET /stream/12.ts  ─┘   (buffer partagé)                       └╌╌╌ source 2 (secours)
```

- Au premier spectateur d'une chaîne, tvhub lance `ffmpeg` sur la première source active. ffmpeg **ne ré-encode pas** : il remet le flux (HLS, MPEG-TS, RTSP…) au format MPEG-TS continu. Le coût CPU est négligeable.
- Les données sont distribuées à tous les spectateurs de la chaîne. Un nouvel arrivant reçoit d'abord les dernières secondes gardées en mémoire. Un spectateur trop lent est déconnecté sans gêner les autres.
- Le flux part vers les spectateurs avec `BUFFER_SECONDS` (3 s) de retard, au rythme des horodatages du flux. Cette réserve sert de marge : si la source échoue, se termine ou se bloque (`SWITCH_AFTER_SECONDS` sans donnée), tvhub lance aussitôt la source suivante pendant que les spectateurs continuent de recevoir la réserve.
- **Raccord sans coupure** : tvhub analyse les images (unités d'accès) du nouveau flux et les compare aux dernières images déjà envoyées. S'il les retrouve (même diffusion, cas habituel entre deux sources d'une même chaîne ou à la reconnexion), il reprend exactement à l'image suivante. Sinon il reprend sur une image clé. Dans les deux cas les horodatages (PTS/DTS/PCR), les compteurs de continuité et les tables PAT/PMT sont réécrits pour que le lecteur voie un seul flux continu. L'onglet *Flux actifs* montre le tampon disponible et le nombre de bascules.
- Si aucune source ne répond après deux tours, les spectateurs sont déconnectés.
- Quand le dernier spectateur part, la connexion à la source est coupée après `IDLE_TIMEOUT_SECONDS`.
- Au rafraîchissement d'une playlist (manuel ou automatique), les sources créées depuis celle-ci suivent le changement d'URL de leur flux (identifié par nom + groupe + tvg-id).

Le lecteur intégré à l'interface utilise [mpegts.js](https://github.com/xqq/mpegts.js) : les navigateurs ne décodent en général que H.264/AAC. Un flux qui ne s'affiche pas dans le navigateur peut très bien fonctionner dans VLC.

## Développement

Prérequis : Go ≥ 1.26, Node ≥ 20, ffmpeg dans le `PATH`.

```bash
go run ./cmd/tvhub            # backend sur :8080 (base dans ./data)
cd web && npm install && npm run dev   # interface sur :5173, API relayée vers :8080
go test ./...
```

| Dossier | Contenu |
|---|---|
| `cmd/tvhub` | Point d'entrée. |
| `internal/m3u` | Analyseur de playlists M3U. |
| `internal/epg` | Lecture des guides XMLTV, rapprochement des noms de chaînes. |
| `internal/probe` | Test d'un flux : mesure, notation, profil (qualité + codec) et nommage. |
| `internal/store` | Persistance SQLite (playlists, flux, chaînes, sources). |
| `internal/stream` | Hubs de diffusion : tampon partagé, bascule et raccord entre sources (`splice.go`), ffmpeg. |
| `internal/api` | API REST, M3U de sortie, points d'accès aux flux. |
| `web` | Interface de gestion (Vue 3 + Vite). |

### API

| Méthode | Chemin | |
|---|---|---|
| GET | `/playlist.m3u` | M3U des chaînes publiées |
| GET | `/stream/{id}.ts` | Flux MPEG-TS d'une chaîne |
| GET/POST | `/api/playlists` | Lister / ajouter (`{name, url}` ou `{name, content}`) |
| PUT/DELETE | `/api/playlists/{id}` | Modifier / supprimer |
| POST | `/api/playlists/{id}/refresh` | Re-télécharger |
| GET | `/api/playlists/{id}/entries?q=&group=&limit=&offset=` | Flux d'une playlist |
| POST/GET/DELETE | `/api/playlists/{id}/test` | Lancer (`{parallel, seconds, entry_ids?, q?, group?}`) / suivre / arrêter un test |
| POST | `/api/playlists/{id}/add-matching` | Importer les flux testés dans leurs chaînes (`{min_verdict: good \| fair, sort, create}`) |
| GET | `/api/entries/{id}/tests` | Historique des tests d'un flux |
| POST | `/api/channels/{id}/sources/sort` | Classer les sources d'une chaîne par performance |
| GET/POST | `/api/channels` | Lister / créer |
| POST | `/api/channels/import` | `{entry_ids, mode: separate \| merge \| append, channel_id?, name?}` |
| GET/PUT/DELETE | `/api/channels/{id}` | Lire / modifier / supprimer |
| POST | `/api/channels/{id}/sources` | Ajouter une source |
| PUT | `/api/channels/{id}/sources/order` | Réordonner `{ids}` |
| PUT/DELETE | `/api/sources/{id}` | Modifier / supprimer une source |
| GET | `/epg.xml` | Guide XMLTV des chaînes publiées |
| GET/POST | `/api/epg/sources` | Lister / ajouter un guide (`{name, url}`) |
| POST | `/api/epg/sources/{id}/refresh` | Re-télécharger un guide |
| GET | `/api/epg/now` | Programme en cours et suivant, par chaîne |
| GET | `/api/status` | Flux actifs |
