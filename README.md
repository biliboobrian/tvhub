# tvhub

Gestionnaire et relais de chaînes TV en direct à partir de playlists M3U.

- **Importer des M3U** (par URL ou par fichier), les parcourir, rechercher, filtrer par groupe, prévisualiser un flux.
- **Portails Stalker** (boîtiers MAG) : avec l'URL du portail et l'adresse MAC de l'abonnement, tvhub récupère les chaînes du portail ; elles se parcourent, se testent et s'importent exactement comme les flux d'un M3U.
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
   Pour un portail Stalker : **Stalker → Ajouter un portail**, avec son URL (ex. `http://portail:8080/c/`) et l'adresse MAC. Le lien de lecture d'une chaîne Stalker ne vit que quelques secondes : tvhub le redemande au portail à chaque ouverture du flux (lecture, test, bascule de source). Supprimer un portail ou une playlist M3U supprime aussi, dans les chaînes, les sources qui en viennent (les chaînes restent, même sans source).
   Dans **Parcourir**, chaque colonne a son filtre (nom, groupe, langue, résultat du test, qualité, codec, débit, stabilité, déjà importé ou non). La langue vient du nom ou du groupe du flux (`FR: TF1`, groupe `GERMANY`…), sinon de la piste audio vue par le test. « Tester » sur une ligne, ou « Tester la stabilité » sur les flux cochés, lance le test à la demande.
2. **Parcourir** la playlist, cocher des flux, puis au choix :
   - *Créer N chaînes* : une chaîne par flux coché ;
   - *Créer 1 chaîne multi-sources* : une seule chaîne, les flux cochés sont ses sources ;
   - *Ajouter comme source* à une chaîne existante.
3. **Chaînes → Modifier** : nom, numéro, logo, groupe, ordre et activation des sources, ajout d'une source par URL.
   Le nom d'une chaîne est épuré (`FR: TF1 FHD ✔` devient `TF1`). Ce qui distingue deux chaînes de même nom, ce sont leurs caractéristiques : format (SD, HD, FHD…), codec, images par seconde, classe de débit (0-2, 2-4, 4-8, 8-15, 15+ Mb/s) et langue. Une chaîne ne contient que des flux qui ont exactement ces caractéristiques : un flux qui diffère va dans la chaîne du même nom qui lui correspond, créée au besoin, y compris quand c'est un test ultérieur qui révèle la différence.
4. Copier l'URL **M3U à donner à vos lecteurs** (en haut de l'interface) dans votre lecteur IPTV.

## Test des flux

À l'import d'une playlist (case à cocher, décochée par défaut) ou à la demande depuis **Parcourir**, tvhub lit chaque flux quelques secondes avec ffmpeg, plusieurs en parallèle, et note :

| Mesure | Détail |
|---|---|
| **Débit réel** | Octets reçus rapportés à la durée de vidéo reçue (vidéo + audio). |
| **Qualité** | Résolution, codec, images/seconde. |
| **Débit / qualité** | Comparé au minimum pour une image correcte : 0,7 Mb/s en 480p, 1 en 576p, 2,2 en 720p, 4 en 1080p, 7 en 1440p, 12 en 4K (×0,6 en HEVC/AV1). « un peu faible » sous ce seuil, « trop faible » sous 60 %. |
| **Stabilité** | Instable si le flux arrive moins vite que le direct, gèle plus de 8 s, est coupé par la source, ou contient 5 erreurs ou plus (paquets corrompus, discontinuités). |
| **Verdict** | Note sur 100 : **Bon** (≥ 80), **Moyen** (≥ 55), **Mauvais**, ou **Hors service**. |

La colonne **Chaîne correspondante** indique la chaîne existante dont le flux porte le nom (« FR: TF1 FHD » → TF1) ou le même `tvg-id`. Un bouton l'y ajoute comme source.

**Import par performance** : « Importer dans les chaînes correspondantes » ajoute d'un coup les flux « Bon » (ou « Bon » et « Moyen ») de la playlist à leurs chaînes. Avec « créer les chaînes manquantes », un flux sans chaîne à son nom donne une nouvelle chaîne (les flux de même nom et de même profil y sont regroupés comme sources). Avec « classer les sources par performance », les sources de ces chaînes sont réordonnées : les flux qui marchent du meilleur score au moins bon, puis les sources jamais testées, puis celles hors service. Cet import peut être enchaîné automatiquement après le test, dès l'ajout de la playlist. Le même classement est disponible chaîne par chaîne dans l'éditeur (« Classer par performance »).

**Résultats conservés** : le dernier résultat de chaque flux est gardé en base tant que son URL ne change pas, ainsi que l'historique de ses 30 derniers tests (clic sur le verdict). Chaque source d'une chaîne garde aussi le résultat de son flux.

Réglages : nombre de tests en parallèle (3 par défaut) et durée par flux (10 s). Chaque test ouvre une connexion chez le fournisseur, qui en limite le nombre : au-delà, il coupe les flux déjà ouverts ou refuse le nouveau. tvhub s'y adapte : un flux coupé pendant que d'autres étaient testés fait baisser le parallélisme et est retesté ; un flux refusé est retesté seul, et s'il passe, le parallélisme baisse aussi. Avec un abonnement à une connexion, les tests finissent donc un par un, et rien d'autre ne doit lire ce fournisseur pendant le test. 

## Chaînes : un nom épuré, des caractéristiques qui distinguent

Le nom d'une chaîne ne porte ni qualité, ni langue, ni décoration : `FR: TF1 FHD ✔`, `TF1 HD [FR]` et `|FR| TF1` donnent tous `TF1`. Ce qui distingue deux chaînes de même nom, c'est leur **profil**, mesuré par le test des flux :

| Caractéristique | Valeurs |
|---|---|
| Format | `SD`, `HD`, `FHD`, `QHD`, `4K`, ou `Audio` pour une radio |
| Codec | `h264`, `hevc`, `mpeg2`, `av1`… |
| Images par seconde | 24, 25, 30, 50, 60 (la valeur mesurée est arrondie à la cadence standard) |
| Débit | classe en Mb/s : 0-2, 2-4, 4-8, 8-15, 15+ |
| Langue | celle annoncée par le nom ou le groupe du flux, sinon celle de sa piste audio |

- **Un profil par chaîne** : une chaîne ne contient que des flux qui ont exactement son profil. Il y a donc autant de chaînes « TF1 » que de profils différents parmi ses flux.
- **Verrouillage automatique** : une chaîne sans profil prend celui de sa première source testée. Il se change à la main dans l'éditeur de chaîne.
- **Ajout d'un flux différent** : ajouter à une chaîne un flux testé d'un autre profil ne le refuse pas, il le range dans la chaîne du même nom qui a ce profil, créée au besoin (même logo, même groupe, même guide).
- **Après un test** : une source dont le test révèle un autre profil que celui de sa chaîne change de chaîne de la même façon. Une chaîne qui perd ainsi toutes ses sources au profit d'une chaîne existante est supprimée.
- **Tolérance sur le débit** : une source mesurée un peu en dehors de la classe de sa chaîne (jusqu'à 25 %) y reste, pour qu'un flux à 4,1 Mb/s un jour et 3,9 le lendemain ne change pas de chaîne à chaque test.
- **Lecture** : une source d'un autre format, codec ou nombre d'images par seconde que sa chaîne n'est jamais lue.
- **Flux non testé** : rien ne dit qu'il diffère, il peut être ajouté à n'importe quelle chaîne ; il sera rangé à son premier test.

## Guide TV (programmes)

Tout est automatique :

- **Détection** : si un M3U annonce son guide (`url-tvg` / `x-tvg-url` dans l'en-tête) ou vient d'un serveur Xtream Codes (`get.php` → `xmltv.php`), le guide est ajouté tout seul. L'onglet **Guide TV** permet aussi d'ajouter n'importe quelle URL XMLTV (`.xml` ou `.xml.gz`), avec des guides publics français en un clic.
- **Association** : une chaîne est reliée au guide par son `tvg-id`. S'il est vide ou inconnu des guides, tvhub le retrouve par le nom (« FR: TF1 FHD » → `TF1.fr`). Il reste modifiable dans l'éditeur de chaîne, avec recherche dans les guides.
- **Recherche** : un onglet cherche un flux par son nom dans toutes les playlists M3U et tous les boîtiers Stalker à la fois, avec les mêmes filtres (langue, résultat du test, qualité, débit, stabilité, utilisation) et les mêmes actions qu'à l'intérieur d'une playlist : tester, aperçu, créer une chaîne, ajouter comme source.
- **Langue par défaut** : le sélecteur de la barre du haut restreint tvhub à une langue. Les listes de flux, la recherche, les tests et tous les imports (manuel, automatique, import général) ne gardent alors que les flux de cette langue ; ceux d'une autre langue ou de langue inconnue sont écartés. Les chaînes déjà créées ne sont pas modifiées.
- **Chaînes en direct seulement** : les films et les épisodes de séries (adresses en `/movie/`, `/series/`, fichiers `.mp4`, `.mkv`…) que listent les fournisseurs ne sont pas enregistrés, sauf si la playlist le demande (« Garder aussi les films et séries »). Ils représentent souvent plus de 80 % d'un M3U.

- **Sources défaillantes** : une source qui n'envoie rien quand elle est lue, alors qu'une autre source de la chaîne fonctionne, passe en fin de liste. Après plus de 3 échecs de suite, elle est retirée de la chaîne ; le compteur repart de zéro dès qu'elle rejoue. Si toutes les sources échouent ensemble (coupure réseau, limite de connexions), rien n'est compté.

- **Scraper** : l'onglet du même nom lit une page web (ou le texte collé d'une page) et y relève les playlists M3U (liens `.m3u`, `get.php?username=…&password=…`, comptes Xtream) et les portails Stalker avec leurs adresses MAC. Sur un forum, les fichiers texte joints aux messages sont lus aussi (une liste d'adresses MAC nommée `portail.exemple_8080.txt` est rattachée à ce portail). Pour un sujet de forum phpBB ou XenForo réservé aux membres, l'identifiant et le mot de passe du forum peuvent être donnés : tvhub s'y connecte le temps de lire la page, sans les enregistrer. Un serveur qui ne répond pas ou renvoie une erreur est banni pour le reste de l'import : ses autres playlists et adresses MAC ne sont pas essayées (un serveur qui refuse seulement un identifiant ou une adresse MAC, par une erreur 401 ou 403, n'est pas banni). L'ajout tourne sur le serveur : il continue si l'onglet ou le navigateur est fermé, et l'onglet en montre l'état au retour. Les sources cochées sont ajoutées comme playlists, avec les mêmes options (chaînes existantes seulement, rafraîchissement, test). Un bouton **Surveiller cette page** l'ajoute à l'onglet **Pages surveillées**, qui les liste et permet de les relire sur-le-champ ou de les retirer : la page est alors relue une fois par jour, avec les pages suivantes du sujet quand le forum les annonce (lien « suivant » de phpBB, XenForo et autres) : les playlists et portails rencontrés pour la première fois sont ajoutés d'eux-mêmes avec ces options, et la lecture suivante repart de la dernière page atteinte (25 pages au plus par lecture). Une source qui a échoué n'est pas réessayée. Pour un forum réservé aux membres, l'identifiant et le mot de passe sont alors enregistrés, en clair, dans la base de tvhub.

- **Import général** : l'onglet du même nom parcourt toutes les playlists M3U et Stalker box à la recherche des flux des chaînes déjà créées (même nom, une fois retirés qualité, langue et symboles), les teste et les ajoute comme sources à la chaîne de mêmes caractéristiques, sans créer de chaîne d'un nouveau nom. Le même critère existe comme filtre en parcourant une playlist, et comme option à l'ajout d'une playlist (« ne garder que les flux des chaînes déjà présentes »). Un flux non testé ne peut pas être ajouté à une chaîne.
- **Numéros** : quatre chiffres, calculés et jamais saisis. Les trois premiers désignent le nom de la chaîne (à partir de 100, partagés par toutes les chaînes de ce nom), le quatrième la qualité : 1 pour la meilleure proposée (format, puis images par seconde, puis débit). Première de la liste, TF1 donne `1001` TF1 FHD 50ips, `1002` TF1 FHD 25ips, `1003` TF1 HD. Seules les chaînes publiées dans le M3U comptent : en désactiver une recalcule les numéros, sans trou. L'ordre des noms se règle par le « rang dans la liste » de l'éditeur. Dans le M3U, le nom est suivi de ce qui distingue la chaîne des autres du même nom, et de rien d'autre.
- **Logos** : le logo vient d'abord du catalogue public [tv-logo/tv-logos](https://github.com/tv-logo/tv-logos) (liste lue sur GitHub une fois par semaine, gardée dans `data/logos.json` ; `LOGO_CATALOG=off` le désactive), cherché par nom épuré et par langue. À défaut, une chaîne reliée à un guide prend le logo de ce guide (celui sur lequel le plus de guides s'accordent), si bien que toutes les chaînes de même nom ont le même logo, quel que soit le fournisseur de leurs flux. Une chaîne inconnue des guides garde le logo de son flux s'il est utilisable (URL `http(s)` complète) ; les chemins relatifs des M3U, qui ne mènent nulle part, sont écartés. Un logo saisi à la main dans l'éditeur n'est jamais remplacé ; vidé, il suit de nouveau le guide.
- **Mise à jour** : les guides sont retéléchargés toutes les 12 h. Seuls les programmes de vos chaînes sont conservés (les guides de fournisseurs décrivent parfois des dizaines de milliers de chaînes).
- **Sortie** : `/epg.xml` contient le guide de vos chaînes publiées ; il est référencé dans l'en-tête de `/playlist.m3u`, donc la plupart des lecteurs le trouvent seuls.
- **Jellyfin, Emby, Kodi** : ces logiciels ne lisent pas l'en-tête du M3U, il faut leur donner l'adresse de `/epg.xml` comme guide XMLTV. Pour qu'ils reconnaissent films, séries, sport, infos et programmes jeunesse, le guide publié reprend les numéros de saison et d'épisode, les images et l'année, et ajoute aux catégories françaises leur équivalent anglais (`Movie`, `Sports`, `News`, `Kids`).
- **Images des programmes** : quand le guide d'une chaîne n'a pas d'image, celle d'un programme du même titre est reprise dans les autres guides chargés ; pour les émissions et séries encore sans image, l'affiche est cherchée par titre exact dans le catalogue public TVmaze et mémorisée (`EPG_IMAGES=off` désactive cette recherche).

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
| `BUFFER_SECONDS` | `5` | Retard gardé entre la source et les spectateurs : c'est la marge qui permet de changer de source sans coupure. |
| `SWITCH_AFTER_SECONDS` | `1` | Silence à partir duquel une source en cours de lecture est considérée comme bloquée et remplacée. |
| `RECONNECT_SECONDS` | `120` | Durée pendant laquelle une chaîne qui était en lecture continue d'essayer de se reconnecter quand plus aucune source ne répond (même s'il n'y en a qu'une). Les spectateurs restent connectés et l'image reprend dès qu'une source revient. |
| `EPG_REFRESH_HOURS` | `12` | Intervalle de retéléchargement des guides TV. |
| `SOURCE_RETEST_HOURS` | `24` | Âge à partir duquel le test d'une source de chaîne est refait automatiquement. `0` pour ne jamais retester. |
| `FLARESOLVERR_URL` | `http://127.0.0.1:8191` dans l'image Docker, *(vide)* sinon | Adresse d'un [FlareSolverr](https://github.com/FlareSolverr/FlareSolverr) : le Scraper lui fait lire les pages protégées contre les robots (Cloudflare), puis poursuit seul avec l'autorisation obtenue. L'image Docker en embarque un, lancé avec tvhub et joignable de lui seul ; donnez une autre adresse pour utiliser le vôtre (celui de l'image n'est alors pas lancé), ou une valeur vide pour vous en passer. |
| `FLARESOLVERR_LOG_LEVEL` | `warning` | Niveau de détail des messages du FlareSolverr de l'image (`info`, `debug`). |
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
- Le flux part vers les spectateurs avec `BUFFER_SECONDS` (5 s) de retard, au rythme des horodatages du flux. Cette réserve sert de marge : si la source échoue, se termine ou se bloque (`SWITCH_AFTER_SECONDS` sans donnée), tvhub lance aussitôt la source suivante pendant que les spectateurs continuent de recevoir la réserve.
- **Raccord sans coupure** : tvhub analyse les images (unités d'accès) du nouveau flux et les compare aux dernières images déjà envoyées. S'il les retrouve (même diffusion, cas habituel entre deux sources d'une même chaîne ou à la reconnexion), il reprend exactement à l'image suivante. Sinon il reprend sur une image clé. Dans les deux cas les horodatages (PTS/DTS/PCR), les compteurs de continuité et les tables PAT/PMT sont réécrits pour que le lecteur voie un seul flux continu. L'onglet *Flux actifs* montre le tampon disponible et le nombre de bascules.
- Si aucune source ne répond après deux tours, les spectateurs sont déconnectés.
- **Limite de connexions** : chaque playlist ou portail peut indiquer combien de connexions simultanées son fournisseur accepte. tvhub n'en ouvre jamais plus : une chaîne dont la source est ainsi occupée passe directement à sa source suivante, sans que la source soit comptée en échec. Les tests d'une playlist respectent la même limite.
- **Test périodique des sources** : les sources des chaînes publiées dont le test a plus de `SOURCE_RETEST_HOURS` sont retestées une par une (10 s chacune), puis celles qui ne jouent plus passent derrière les autres. Une source n'est pas testée pendant que sa chaîne est regardée, ni pendant qu'un autre flux de sa playlist est en lecture.
- **Historique de lecture** : chaque connexion à une source (durée, volume, façon dont elle s'est terminée) est gardée 90 jours. L'onglet *Statistiques* en tire le temps de lecture par jour, les chaînes les plus regardées et la tenue de chaque source.
- **Journal** : l'onglet *Journal* garde 14 jours ce qui se passe sur le serveur : chaque lecteur qui se connecte à une chaîne, la quitte ou est refusé (adresse, lecteur, durée, volume), la vie de chaque flux (source connectée, source muette ou bloquée, changement de source à l'image près ou non, tampon vide, abandon, bilan à l'arrêt) et les erreurs du serveur avec leur pile d'appels (rafraîchissements, guides, tests, API, paniques). Il se filtre par type, niveau et texte, et se met à jour en direct. Les mêmes lignes sortent sur la sortie d'erreur (`docker logs`).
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
| `internal/scrape` | Repère les playlists M3U et les portails Stalker dans le texte d'une page web. |
| `internal/stalker` | Client des portails Stalker / Ministra (connexion par MAC, chaînes, liens de lecture). |
| `internal/epg` | Lecture des guides XMLTV, rapprochement des noms de chaînes. |
| `internal/probe` | Test d'un flux : mesure, notation, profil (format, codec, images/s, débit, langue) et nom épuré. |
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
| POST | `/api/playlists` | Ajouter un portail Stalker : `{kind: "stalker", name, url, mac}` |
| POST | `/api/scrape` | Lire une page (`{url}`, et `login: {username, password}` pour un forum phpBB ou XenForo) ou un texte (`{text}`) : renvoie les M3U et portails Stalker trouvés, sans rien ajouter |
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
| GET | `/api/stats` | Statistiques de la base et de la lecture en cours |
| GET | `/api/journal` | Journal, du plus récent au plus ancien (`kind`, `level`, `q`, `before`, `after`, `limit`) |
| DELETE | `/api/journal` | Vide le journal |
