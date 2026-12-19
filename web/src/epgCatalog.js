// Public XMLTV guides offered as one-click additions, by country.
// Every address was checked to answer when it was added here; these are
// community services that may change or disappear.
const share = (code) => `https://epgshare01.online/epgshare01/epg_ripper_${code}.xml.gz`
const pw = (code) => `https://epg.pw/xmltv/epg_${code}.xml.gz`
const org = (code) => `https://iptv-epg.org/files/epg-${code}.xml.gz`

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
  ]),
  country('Belgique', [['epgshare01', share('BE2')], ['iptv-epg.org', org('be')]]),
  country('Suisse', [['epgshare01', share('CH1')], ['iptv-epg.org', org('ch')]]),
  country('Canada', [['epgshare01', share('CA2')], ['epg.pw', pw('CA')], ['iptv-epg.org', org('ca')]]),
  country('Royaume-Uni', [['epgshare01', share('UK1')], ['epg.pw', pw('GB')], ['iptv-epg.org', org('gb')]]),
  country('Allemagne', [['epgshare01', share('DE1')], ['epg.pw', pw('DE')], ['iptv-epg.org', org('de')]]),
  country('Espagne', [['epgshare01', share('ES1')], ['epg.pw', pw('ES')], ['iptv-epg.org', org('es')]]),
  country('Italie', [['epgshare01', share('IT1')], ['iptv-epg.org', org('it')]]),
  country('Portugal', [['epgshare01', share('PT1')], ['iptv-epg.org', org('pt')]]),
  country('Pays-Bas', [['epgshare01', share('NL1')], ['iptv-epg.org', org('nl')]]),
  country('États-Unis', [['epgshare01', share('US2')], ['epg.pw', pw('US')], ['iptv-epg.org', org('us')]]),
]
