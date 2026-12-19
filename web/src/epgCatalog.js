// Public XMLTV guides offered as one-click additions, by country.
// Every address was checked to answer when it was added here; these are
// community services that may change or disappear.
const share = (code) => `https://epgshare01.online/epgshare01/epg_ripper_${code}.xml.gz`
const pw = (code) => `https://epg.pw/xmltv/epg_${code}.xml.gz`
const org = (code) => `https://iptv-epg.org/files/epg-${code}.xml.gz`
const catchup = (code) => `https://raw.githubusercontent.com/Catch-up-TV-and-More/xmltv/master/tv_guide_${code}.xml`
const mjh = (path) => `https://i.mjh.nz/${path}`

const country = (name, entries) => ({
  name,
  guides: entries.map(([provider, url, label]) => ({ provider, url, name: `${label || name} (${provider})` })),
})

export const EPG_CATALOG = [
  country('France', [
    ['xmltvfr.fr', 'https://xmltvfr.fr/xmltv/xmltv_tnt.xml.gz', 'TNT française'],
    ['xmltvfr.fr', 'https://xmltvfr.fr/xmltv/xmltv_fr.xml.gz', 'France : TNT, câble, satellite'],
    ['xmltvfr.fr', 'https://xmltvfr.fr/xmltv/xmltv.xml.gz', 'Toutes les chaînes'],
    ['epgshare01', share('FR1')],
    ['epg.pw', pw('FR')],
    ['iptv-epg.org', org('fr')],
    ['Catch-up TV & More', catchup('fr')],
    ['i.mjh.nz', mjh('PlutoTV/fr.xml'), 'Pluto TV France'],
    ['i.mjh.nz', mjh('SamsungTVPlus/fr.xml'), 'Samsung TV Plus France'],
    ['i.mjh.nz', mjh('Plex/fr.xml'), 'Plex France'],
  ]),
  country('Sport', [['epgshare01', share('BEIN1'), 'beIN Sports'], ['epgshare01', share('US_SPORTS1'), 'Sport États-Unis'], ['epgshare01', share('SPORTKLUB1'), 'Sport Klub'], ['epgshare01', share('FANDUEL1'), 'FanDuel Sports']]),
  country('Chaînes gratuites (FAST)', [['i.mjh.nz', mjh('PlutoTV/all.xml.gz'), 'Pluto TV, tous pays'], ['i.mjh.nz', mjh('SamsungTVPlus/all.xml.gz'), 'Samsung TV Plus, tous pays'], ['epgshare01', share('PLEX1'), 'Plex'], ['epgshare01', share('RAKUTEN1'), 'Rakuten TV']]),
  country('International', [['Catch-up TV & More', catchup('wo'), 'Chaînes internationales']]),
  country('Belgique', [['epgshare01', share('BE2')], ['iptv-epg.org', org('be')], ['Catch-up TV & More', catchup('be')]]),
  country('Suisse', [['epgshare01', share('CH1')], ['iptv-epg.org', org('ch')], ['Catch-up TV & More', catchup('ch')]]),
  country('Luxembourg', [['epgshare01', share('LU1')], ['iptv-epg.org', org('lu')]]),
  country('Canada', [['epgshare01', share('CA2')], ['epg.pw', pw('CA')], ['iptv-epg.org', org('ca')]]),
  country('Royaume-Uni', [['epgshare01', share('UK1')], ['epg.pw', pw('GB')], ['iptv-epg.org', org('gb')], ['Catch-up TV & More', catchup('uk')]]),
  country('Irlande', [['epgshare01', share('IE1')]]),
  country('Allemagne', [['epgshare01', share('DE1')], ['epg.pw', pw('DE')], ['iptv-epg.org', org('de')]]),
  country('Autriche', [['epgshare01', share('AT1')], ['iptv-epg.org', org('at')]]),
  country('Espagne', [['epgshare01', share('ES1')], ['epg.pw', pw('ES')], ['iptv-epg.org', org('es')]]),
  country('Italie', [['epgshare01', share('IT1')], ['iptv-epg.org', org('it')]]),
  country('Portugal', [['epgshare01', share('PT1')], ['iptv-epg.org', org('pt')]]),
  country('Pays-Bas', [['epgshare01', share('NL1')], ['iptv-epg.org', org('nl')]]),
  country('Danemark', [['epgshare01', share('DK1')], ['iptv-epg.org', org('dk')]]),
  country('Suède', [['epgshare01', share('SE1')], ['iptv-epg.org', org('se')]]),
  country('Norvège', [['epgshare01', share('NO1')], ['iptv-epg.org', org('no')]]),
  country('Finlande', [['epgshare01', share('FI1')], ['iptv-epg.org', org('fi')]]),
  country('Pologne', [['epgshare01', share('PL1')], ['iptv-epg.org', org('pl')]]),
  country('Tchéquie', [['epgshare01', share('CZ1')], ['iptv-epg.org', org('cz')]]),
  country('Slovaquie', [['epgshare01', share('SK1')]]),
  country('Hongrie', [['epgshare01', share('HU1')], ['iptv-epg.org', org('hu')]]),
  country('Roumanie', [['epgshare01', share('RO1')], ['iptv-epg.org', org('ro')]]),
  country('Bulgarie', [['epgshare01', share('BG1')], ['iptv-epg.org', org('bg')]]),
  country('Grèce', [['epgshare01', share('GR1')], ['iptv-epg.org', org('gr')]]),
  country('Croatie', [['epgshare01', share('HR1')], ['iptv-epg.org', org('hr')]]),
  country('Serbie', [['epgshare01', share('RS1')], ['iptv-epg.org', org('rs')]]),
  country('Bosnie-Herzégovine', [['epgshare01', share('BA1')], ['iptv-epg.org', org('ba')]]),
  country('Albanie', [['epgshare01', share('AL1')], ['iptv-epg.org', org('al')]]),
  country('Ukraine', [['epgshare01', share('UA1')], ['iptv-epg.org', org('ua')]]),
  country('Russie', [['epg.pw', pw('RU')], ['iptv-epg.org', org('ru')]]),
  country('Turquie', [['epgshare01', share('TR1')], ['iptv-epg.org', org('tr')]]),
  country('Israël', [['epgshare01', share('IL1')], ['iptv-epg.org', org('il')]]),
  country('Émirats arabes unis', [['epgshare01', share('AE1')], ['iptv-epg.org', org('ae')]]),
  country('Arabie saoudite', [['iptv-epg.org', org('sa')]]),
  country('Égypte', [['iptv-epg.org', org('eg')]]),
  country('Afrique du Sud', [['epgshare01', share('ZA1')], ['epg.pw', pw('ZA')], ['iptv-epg.org', org('za')]]),
  country('États-Unis', [['epgshare01', share('US2')], ['epg.pw', pw('US')], ['iptv-epg.org', org('us')]]),
  country('Mexique', [['epgshare01', share('MX1')], ['iptv-epg.org', org('mx')]]),
  country('Brésil', [['epgshare01', share('BR1')], ['epg.pw', pw('BR')], ['iptv-epg.org', org('br')]]),
  country('Argentine', [['epgshare01', share('AR1')], ['iptv-epg.org', org('ar')]]),
  country('Chili', [['epgshare01', share('CL1')], ['iptv-epg.org', org('cl')]]),
  country('Colombie', [['epgshare01', share('CO1')], ['iptv-epg.org', org('co')]]),
  country('Inde', [['epgshare01', share('IN1')], ['epg.pw', pw('IN')], ['iptv-epg.org', org('in')]]),
  country('Japon', [['epgshare01', share('JP1')], ['epg.pw', pw('JP')], ['iptv-epg.org', org('jp')]]),
  country('Corée du Sud', [['epgshare01', share('KR1')], ['iptv-epg.org', org('kr')]]),
  country('Australie', [['epgshare01', share('AU1')], ['epg.pw', pw('AU')], ['iptv-epg.org', org('au')]]),
  country('Nouvelle-Zélande', [['epgshare01', share('NZ1')], ['epg.pw', pw('NZ')], ['iptv-epg.org', org('nz')]]),
]
