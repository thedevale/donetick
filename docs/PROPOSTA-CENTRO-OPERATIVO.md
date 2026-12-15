# Proposta: Donetick come centro operativo (fork alexdev)

Stato: **proposta approvata il 15/12/2026, implementazione per fasi.**

Decisioni prese:

- le integrazioni (Review Server, My-Invoices, sincronizzazione AnyType) le aggiorna Ale
  separatamente: qui si prepara solo il lato Donetick;
- il client OAuth Google va creato (istruzioni alla fase 4a);
- Google Tasks usa **una lista unica "Donetick"**; nessuna creazione di attività da Google
  (niente lista "Nuove"): da Google tornano solo completamenti, riaperture e spostamenti di data.

 Riferimenti `file:riga` al ramo `alexdev`
(backend `donetick`, frontend `donetick-frontend`) al 15/12/2026.

Principi che valgono per tutte le fasi:

- nessuna riscrittura: ogni modifica a codice upstream resta segnata `fork alexdev`;
- i campi nuovi sono **opzionali**; una chiamata che non li manda si comporta come oggi;
- `PUT /api/v1/chores/` oggi riscrive tutte le colonne (`handler.go:1106-1134`): ogni campo
  nuovo viene **conservato quando assente**, come già succede per `completionActions`
  (`handler.go:998`); anche `null` lo conserva, solo `[]` (o il valore vuoto del campo) lo
  svuota. Così un client che manda tutto l'oggetto con `null` non cancella dati per sbaglio;
- descrizioni, cronologia, scadenze, `syncVersion` e identificativi esistenti non si toccano.

---

## Cosa c'è oggi (punti rilevanti)

| Tema | Stato attuale |
|---|---|
| Link | `ExternalLinks.js` estrae **un solo** link (`getFirstLink`), accetta solo `http/https/mailto/tel`, mostra l'hostname. `anytype://` viene scartato: i task Altrove con `Apri: <a href="anytype://…">` non hanno chip. |
| Uso dei link | `ChoreView` (max 2: titolo + descrizione), `ChoreCard`, `CompactChoreCard`, `ProjectBoardCard`, `ProjectTaskRow`. |
| Metadati | Le integrazioni scrivono tutto nella descrizione: `ID Review Server: review-server:todo:…`, `my-invoices:project:198 · ref:…`, `Scadenza derivata: …`, `Scadenza esplicita: …`, `Si chiude da sola quando…`, `AnyType: Testare · priorità Alta`. |
| `completionActions` | Azioni su *Things* eseguite al completamento (`completion_action.go`). Nessun rapporto con i link: restano come sono. |
| Completamento | Nessun "veto" della fonte: le integrazioni osservano Donetick e riaprono/ricreano. Undo solo entro 5 minuti. |
| Eventi | Webhook di circle (solo created/completed/skipped), realtime SSE/WS, `sync_version` per circle. Nessun pub/sub interno. |
| Segreti | Nessuna cifratura a riposo (MFA e token calendario in chiaro, API token come SHA-256). Librerie `golang.org/x/oauth2` e `google.golang.org/api` già in `go.mod`. |
| ICS | Per utente (`calendar_tokens`), disattivabile cancellando l'URL. |

---

## FASE 1 — Collegamenti operativi (solo frontend)

### `src/utils/ExternalLinks.js`

- **Protocolli consentiti, lista esplicita**:
  `ALLOWED_PROTOCOLS = ['http:', 'https:', 'mailto:', 'tel:', 'anytype:']`. Tutto il resto
  (`javascript:`, `data:`, `file:`, `intent:`…) viene scartato. Un solo punto di validazione
  (`parseAllowedUrl`) usato da estrazione, azioni (fase 2) e apertura.
- **Nuovo tipo** `LINK_TYPES.anytype` con etichetta di ripiego "AnyType".
- **Più link**: `getLinks(...values)` restituisce tutti i link, in ordine, senza duplicati
  (per `href`). Prende prima le ancore `<a href>` (tutte, non solo la prima), poi gli URL nel
  testo che non stanno già dentro un'ancora, poi email e telefoni.
- **Testo dell'ancora**: l'etichetta è il testo leggibile dell'`<a>` (entità HTML decodificate,
  tag interni rimossi). Se il testo è vuoto o è l'URL stesso → etichetta di ripiego
  (hostname, indirizzo, numero, "AnyType").
- **Compatibilità**: `getFirstLink` e `splitTextAtFirstLink` restano con la stessa firma
  (`getFirstLink` = `getLinks(...)[0]`), così il titolo continua a mostrare il link "in linea".

### Apertura (`openExternalLink`)

| Ambiente | `http/https` | `anytype://` | `mailto/tel` |
|---|---|---|---|
| Browser desktop | nuova scheda (come oggi) | `window.location.href` → il browser chiede di aprire AnyType | OS (come oggi) |
| Android (Capacitor) | `Browser.open` (come oggi) | navigazione del WebView: il `BridgeWebViewClient` di Capacitor lancia un `Intent.ACTION_VIEW` verso l'app AnyType | OS |
| iOS | come Android (`UIApplication.open`) | come Android | OS |

**Ripiego**: un deep link non dice se l'app esiste. Dopo il tentativo aspetto ~1,5 s: se la
pagina non ha perso il focus (`blur`/`visibilitychange` non arrivati) mostro uno snackbar
"AnyType non si è aperto" con **Copia collegamento** (riuso `utils/Clipboard.js`). In più il
chip ha sempre, con pressione lunga / tasto destro, il menu *Apri · Copia collegamento*.

### Componenti

- `ExternalLinkChip`: icona per `anytype`, etichetta = testo dell'ancora, menu *Copia*.
- `ChoreView`: tutti i link (titolo + descrizione), deduplicati.
- `CompactChoreCard`, `ChoreCard`, `ProjectBoardCard`, `ProjectTaskRow`: al massimo 2 chip
  + "+N" che apre il dettaglio.

### Test (`node --test`, stile `tests/*.test.mjs`)

- `external-links.test.mjs`: allowlist (incluso `javascript:` in `href` e con maiuscole/spazi),
  `anytype://object?objectId=…&spaceId=…` con `&amp;`, più ancore, testo dell'ancora vs URL,
  duplicati, descrizioni reali dei task 30, 35, 74, 91, 98, 105 (anonimizzate), compatibilità
  di `getFirstLink`/`splitTextAtFirstLink`.
- render delle card con 0/1/3 link (pattern di `project-task-row.test.mjs`).

---

## FASE 2 — Azioni strutturate (`actions`)

### Schema

Nuova colonna `chores.actions` (JSON, `serializer:json`, come `completionActions`).

```json
"actions": [
  { "type": "chatgpt", "label": "Programma con ChatGPT", "prompt": "Programma la live …", "primary": true, "order": 0 },
  { "type": "link", "label": "Apri Review Server", "url": "https://review.alemrx.it/", "order": 1 }
]
```

| Campo | Regole |
|---|---|
| `type` | `link` \| `chatgpt` (altri valori → 400; estendibile) |
| `label` | obbligatoria, 1–60 caratteri, testo semplice |
| `url` | solo per `link`; stessa allowlist della fase 1 (`http/https/mailto/tel/anytype`) |
| `prompt` | solo per `chatgpt`; 1–4000 caratteri |
| `primary` | al massimo una azione `true` |
| `order` | intero ≥ 0; a parità vale l'ordine dell'array |

Massimo 10 azioni. Validazione in `validateChoreActions` accanto a `validateCompletionActions`
(`handler.go:5071`). Nome JSON `actions`, distinto da `completionActions` (che resta "cosa fa
il completamento"; `actions` è "da dove lavoro").

### Comportamento

- `link`: apre con `openExternalLink` (fase 1), **nessuna** chiamata alla fonte.
- `chatgpt`: apre `https://chatgpt.com/?q=` + `encodeURIComponent(prompt)`; accanto sempre
  **Copia prompt**. Se l'URL supera ~8000 caratteri si offre solo la copia. Il parametro `q`
  non è un'API garantita: il pulsante principale resta comunque utile grazie alla copia.
- Vista compatta: al massimo 2 azioni (la `primary` prima, poi per `order`). Dettaglio: tutte.
- Se una chore non ha `actions`, si vedono i link della descrizione come in fase 1. Se le ha,
  i link della descrizione che coincidono con un'azione non vengono ripetuti.

### Dove passa

- REST: `POST/PUT /api/v1/chores/`, risposte di `GET`, `GET /chores/:id/details`
  (`ChoreDetail` è una select scritta a mano: va aggiunta la colonna), `/sync/changes`.
- API lite `/eapi/v1/chore` (create/update) perché le integrazioni possano scriverle.
- MCP: `actions` in `create_chore`/`update_chore` (schema + `choreArguments` + `apply`),
  restituito da `get_chore`/`list_chores`.
- Editor (`ChoreEdit.jsx`): sezione "Azioni" con lista ordinabile, riusando i controlli già
  usati per le completion actions.

### Esempi dalla richiesta

| Attività | actions |
|---|---|
| Programmare una live | `chatgpt` "Programma con ChatGPT" (primary), `link` "Apri Review Server" |
| Pubblicare un post Altrove | `link` "Apri in AnyType" → `anytype://object?…` |
| Montare un video | `link` "Apri in Notion", `link` "Apri Review Server" |
| Gestire un ticket | `link` "Apri ticket" |
| Estratto conto Revolut | `link` "Apri modulo" → modulo n8n |

---

## FASE 3 — Metadati strutturati

### Cosa esiste già e **non** duplico

`nextDueDate` resta la **scadenza effettiva/ufficiale**; `allDay`, `priority`, `labelsV2`,
`projectId`, `isPrivate`, `completionActions` restano com'erano.

### Campi nuovi (tutti opzionali)

Colonne vere (non un blob), perché servono indici e filtri (upsert idempotente delle
integrazioni, sincronizzazione Google Tasks):

| API (JSON) | Colonna | Tipo | Note |
|---|---|---|---|
| `source.system` | `source_system` | varchar(40) | `review-server`, `my-invoices`, `anytype`, `n8n`… minuscolo |
| `source.externalId` | `source_external_id` | varchar(255) | stabile nella fonte, senza prefisso di sistema |
| `source.url` | `source_url` | text | URL dell'oggetto originale (allowlist fase 1) |
| `source.completionMode` | `completion_mode` | varchar(20) | `manual` (default implicito) \| `source_verified` \| `bidirectional` |
| `source.sync.status` | `source_sync_status` | varchar(20) | `ok` \| `pending` \| `error` \| `stale` |
| `source.sync.at` | `source_synced_at` | timestamp | ultimo aggiornamento scritto dalla fonte |
| `source.sync.error` | `source_sync_error` | varchar(500) | breve, senza segreti |
| `dueOrigin` | `due_origin` | varchar(10) | `explicit` \| `derived` \| `manual` |
| `dueReason` | `due_reason` | varchar(500) | motivazione della scadenza derivata |
| `eventAt` | `event_at` | timestamp | data dell'evento (es. la live del 16/12 20:30), distinta dalla scadenza |
| `eventAllDay` | `event_all_day` | bool | |
| `plannedDate` | `planned_date` | varchar(10) `YYYY-MM-DD` | giorno in cui lavoro, distinto dalla scadenza |

- Indice **unico** `(circle_id, source_system, source_external_id)` (i NULL non collidono):
  le integrazioni possono fare upsert senza cercare l'ID nel testo. Nuovo endpoint di lettura
  `GET /api/v1/chores/by-source?system=…&externalId=…` (con scope token di lettura).
- **Separazione**: questi campi sono informativi. `completionMode` **non** cambia il
  completamento in Donetick (le integrazioni continuano a verificare e riaprire come oggi);
  serve all'interfaccia (avviso "si chiude da sola") e a Google Tasks (fase 4).
- **Proprietà dei campi**: se `source.system` è valorizzato, titolo e scadenza ufficiale sono
  "della fonte". In Donetick resta modificabile tutto come oggi (non cambio la semantica);
  la regola vale per i canali nuovi (Google Tasks).

### Spostamento graduale fuori dalla descrizione

1. Donetick accetta i campi (REST, lite, MCP, sync) e li mostra nel dettaglio in un riquadro
   "Fonte" (sistema, link all'originale, origine della scadenza e motivo, evento,
   pianificazione, stato della sincronizzazione).
2. Migrazione dati **in sola lettura per primo**: il dry-run (`GET /api/v1/chores/metadata-backfill`,
   tool MCP `preview_metadata_backfill`) riconosce nelle
   descrizioni `review-server:todo:<id>`, `my-invoices:project:<n>`, `objectId=` AnyType,
   `Scadenza derivata/esplicita` e stampa cosa valorizzerebbe. Si applica solo dopo il tuo ok,
   scrivendo **solo** le colonne nuove (descrizioni intatte).
3. Le integrazioni iniziano a scrivere `source`, `actions`, `dueOrigin`… e, quando lo fanno,
   smettono di mettere le righe tecniche nella descrizione. Questo passo si fa nei rispettivi
   progetti (vedi domande).

### Test

Persistenza (create, PUT senza i campi o con `null` → conservati, PUT con valore vuoto → svuotati), validazione,
unicità `(system, externalId)`, `/sync/changes`, `ChoreDetail`, API lite, MCP, migrazione
(dry-run non scrive).

---

## FASE 4 — Google Tasks (integrazione personale)

### Accesso e privacy

- Attivabile solo se `google_tasks.enabled: true` **e** l'utente è in
  `google_tasks.allowed_user_ids` (per questa installazione: il tuo id). Per gli altri la
  sezione non compare e le rotte rispondono 404.
- OAuth 2.0 web flow, scope unico `https://www.googleapis.com/auth/tasks`, `access_type=offline`,
  PKCE e `state` firmato legato all'utente. Il callback è sul **backend**; poi redirect alle
  impostazioni. Su Android il consenso si apre nel browser di sistema.
- **Refresh token cifrato** AES-256-GCM con chiave da env `DT_GOOGLE_TASKS_ENCRYPTION_KEY`
  (32 byte base64; senza chiave l'integrazione non si avvia), `user_id` come dato associato.
  Access token solo in memoria. `client_id/secret` da config/env.
- Le rotte di Google Tasks **non** entrano nell'allowlist degli scope dei token
  (`auth/scopes.go`): niente accesso da API token né da MCP. Nessun token nei log o nelle
  risposte (lo stato mostra solo email dell'account, scadenze ed errori sintetici).
- Disconnessione: revoca su `oauth2.googleapis.com/revoke`, cancellazione dei token e dei
  legami; **le liste e i task su Google restano** (nessuna cancellazione involontaria).
- Cancellazione account Donetick: tabelle nuove aggiunte a `deletion_service.go`.
- ⚠️ Un client OAuth Google in stato *Testing* fa scadere i refresh token dopo 7 giorni:
  l'app va messa *In production* (per uso personale basta, con schermata "app non verificata").

### Tabelle nuove

| Tabella | Contenuto |
|---|---|
| `gtasks_accounts` | `user_id` PK, `google_sub`, `email`, `refresh_token_enc`, `scopes`, `status`, `connected_at`, `last_error` |
| `gtasks_settings` | `user_id` PK, `enabled`, `layout` (`per_project` \| `single_list`), `direction` (`push` \| `both`), `project_ids` (JSON), `include_undated`, `include_recurring`, `horizon_days` (null = nessuno), `poll_seconds` (60), `reconcile_minutes` (360), `notes_excerpt` (false) |
| `gtasks_lists` | `id`, `user_id`, `project_id` (null = lista unica), `role` (`project` \| `single` \| `inbox`), `google_list_id`, `created_by_donetick`, `pull_cursor`, `last_full_sync` — unico `(user_id, role, project_id)` e `(user_id, google_list_id)` |
| `gtasks_links` | `id`, `user_id`, `chore_id`, `occurrence_key`, `google_list_id`, `google_task_id`, `pushed_hash`, `pushed_updated`, `state` (`open` \| `completed` \| `remote_deleted` \| `detached`) — unico `(user_id, google_task_id)` e `(user_id, chore_id, occurrence_key)` |
| `gtasks_outbox` | `id`, `user_id`, `chore_id`, `reason`, `attempts`, `next_attempt_at`, `last_error` — una riga pendente per `(user_id, chore_id)`: le modifiche ravvicinate si fondono |
| `gtasks_selection` | `user_id`, `chore_id`: attività selezionate esplicitamente anche se non assegnate |

`occurrence_key` = `chore_id` + giorno locale della scadenza dell'occorrenza (o `nodate`).
Lista creata da Donetick: una sola, "Donetick" (`layout = single_list`; `per_project` resta
possibile in futuro ma non si implementa ora). **Non** riuso né modifico liste preesistenti se non le scegli tu.

### Cosa si sincronizza

Attività **attive**, visibili all'utente con lo stesso predicato privacy dei feed
(`privacyPredicate`, `repository.go:73`), nei progetti scelti, e **assegnate a te**
(`assignedTo` o `assignees`) oppure presenti in `gtasks_selection`; poi i filtri
"senza data", "ricorrenti", "orizzonte".

| Google Tasks | Da Donetick |
|---|---|
| `title` | `name` senza link e senza identificativi (riuso `splitTextAtFirstLink`) |
| `notes` | riga orari se persi (es. "⏰ 20:30 · scadenza ufficiale 16/12"), evento, fonte ("Review Server"), azioni principali per nome, link `https://<public_host>/chores/<id>`. **Niente descrizione completa** (estratto di 200 caratteri solo se attivi `notes_excerpt`). |
| `due` | `plannedDate` se c'è, altrimenti giorno locale di `nextDueDate` (fuso della chore → utente → server, come per all-day); senza data → senza `due` |
| `status` | `completed` dopo il completamento dell'occorrenza |

Orari, scadenza ufficiale, priorità e metadati restano in Donetick: Google riceve solo il giorno.

### Donetick → Google (push)

- **Rilevamento**: il worker legge le chore con `sync_version > cursore` del circle (stessa
  query di `/sync/changes`, `repository.go:675`) e le tombstone: copre REST, API lite, MCP,
  integrazioni e trigger delle Things. Più un "risveglio" immediato: un hook nel
  broadcaster realtime (un solo punto, già chiamato da create/edit/complete/archive/skip)
  sveglia il worker, così la latenza tipica è di pochi secondi senza polling aggressivo.
- **Coda persistente** `gtasks_outbox` con retry esponenziale (1 s → 15 min, jitter), gestione
  di 429/403 `rateLimitExceeded`/5xx, rinnovo del token su 401.
- **Idempotenza**: prima di scrivere confronto `pushed_hash` (titolo+note+data+stato): se non
  è cambiato niente non chiamo Google.
- Archiviazione o eliminazione in Donetick, o uscita dai filtri → il task creato da Donetick
  viene tolto dalla lista Donetick (è una proiezione, non un dato tuo su Google).
- Misure: per ogni push salvo l'istante della modifica e della risposta Google; in impostazioni
  "ultima propagazione: 2,1 s". La comparsa in Google Calendar **non** dipende da noi e si
  misura a parte.

### Google → Donetick (pull)

- Ogni `poll_seconds` (60) per lista: `tasks.list` con `updatedMin = cursore − 2 min`,
  `showCompleted`, `showHidden`, `showDeleted`, paginazione `maxResults=100`. Riconciliazione
  completa ogni `reconcile_minutes` (360) senza `updatedMin`. Comando **Sincronizza ora**.
- **Anti-loop**: se `updated` del task coincide con `pushed_updated` e il contenuto con
  `pushed_hash`, è la nostra eco e si ignora.
- **Concorrenza**: un solo worker per utente (mutex in processo; il deploy è a istanza singola),
  ogni scrittura su Donetick passa dal controllo `syncVersion`/`updatedAt` esistente: se la
  chore è cambiata nel frattempo vince Donetick e il task viene ripubblicato.

### Politica dei conflitti, campo per campo

| Campo modificato su Google | Chore nativa (senza `source`) | Chore da integrazione (`source.system`) |
|---|---|---|
| Completato | `POST /chores/:id/do` per l'occorrenza collegata | idem: stesso percorso; la fonte può riaprire e Google lo rifletterà |
| Riaperto (completato → da fare) | entro la finestra di undo (5 min, stesso utente) → undo; dopo → si ripubblica lo stato Donetick | si ripubblica lo stato Donetick |
| Titolo | applicato a `name` (se Donetick non è cambiato dopo l'ultimo push; altrimenti vince Donetick) | ignorato, ripubblicato (proprietà della fonte) |
| Data spostata | se la chore ha `plannedDate` → `plannedDate`; altrimenti nuova scadenza sullo stesso orario/all-day (come "Cambia scadenza", con cronologia *rescheduled*) | solo `plannedDate`, mai la scadenza ufficiale |
| Data tolta | toglie `plannedDate`; la scadenza ufficiale non si tocca e la data torna su Google | idem |
| Note | ignorate (sono generate) e ripubblicate | idem |
| Eliminato / nascosto | nessuna eliminazione in Donetick; legame `remote_deleted`, non lo ricreo per quella occorrenza; in impostazioni "N tolte da Google · Ripristina" | idem |
| Spostato in un'altra lista | ignorato, riportato nella lista giusta | idem |

Il completamento da Google **non** chiama il repository direttamente: il worker esegue la
stessa rotta del client (come fa già l'MCP con `callAPI`, `mcp/handler.go:345`) con un JWT
interno di breve durata per l'utente, così valgono `CanComplete`, approvazioni, finestra di
completamento, webhook, notifiche, realtime e cronologia. Nessuna scorciatoia via API lite.

### Ricorrenze

- Donetick calcola tutto; su Google va **solo l'occorrenza corrente** (task senza ripetizione).
- Completamento (da qualunque lato) → il task dell'occorrenza resta *completato* su Google
  (cronologia visibile), Donetick calcola la successiva, il worker crea un task nuovo con una
  nuova `occurrence_key`.
- **Idempotenza**: un completamento letto da Google viene applicato solo se la chore è ancora
  su quella `occurrence_key`. Se la fonte o tu l'avete già completata, non si completa due volte.
- Test su: mensile, trimestrale (ogni 3 mesi), giorno 31 / ultimo giorno del mese, settimanale
  per giorni, annuale, rolling, all-day a cavallo del cambio d'ora (marzo/ottobre Europe/Rome).

### Creazione da Google

Non prevista (decisione del 15/12): un task aggiunto a mano nella lista "Donetick" non diventa
una chore; viene lasciato com'è e segnalato in impostazioni come "non collegato".

### Impostazioni (`Settings → Google Tasks`, solo per gli utenti ammessi)

Collega/scollega account · disposizione liste e progetti · direzione · intervallo · ultima
sincronizzazione riuscita · ultimo errore · numero di attività sincronizzate ·
**Sincronizza ora** · **Anteprima** · rimando al calendario ICS con il pulsante per
disattivarlo (l'ICS resta com'è).

### Dry-run (prima della produzione)

`GET /api/v1/integrations/google-tasks/preview` e il pulsante **Anteprima**: liste che
verrebbero create, per ciascuna le attività (titolo, data, note generate) e le escluse con il
motivo (non assegnata, senza data, ricorrente, oltre l'orizzonte, privata). Funziona anche
senza account collegato. Te lo mostro sui dati reali prima di attivare il push.

### Test

Cifratura/decifratura e chiave mancante; OAuth `state`/PKCE; utente non ammesso → 404;
isolamento (l'utente B non vede né usa l'account di A, nessuna chore di altri membri o
privata); token assenti da risposte, log e MCP; push idempotente; pull con `updatedMin`,
paginazione, completati/nascosti/eliminati; eco ignorata; modifiche concorrenti; completamento
e riapertura; ricorrenze; 429/5xx con backoff (client HTTP finto); disconnessione senza
cancellazioni. Client Google dietro un'interfaccia, con un server finto `httptest`.

---

## API e compatibilità (riassunto)

- REST, `/sync/changes`, API lite e MCP: `actions`, `source`, `dueOrigin`, `dueReason`,
  `eventAt`, `eventAllDay`, `plannedDate`. Le chiamate attuali funzionano senza modifiche.
- App offline/mobile: i campi nuovi viaggiano dentro la chore; verifico che la cache offline e
  i comandi in coda (`pendingCommands`) non li perdano in un `PUT`.
- Swagger rigenerato, `docs/FORK-ALEXDEV.md` aggiornato.

## Ordine di lavoro

1. Fase 1 (frontend) → test → tua prova.
2. Fase 2 (backend + MCP + frontend) → test.
3. Fase 3 (campi + riquadro Fonte + dry-run migrazione) → test.
4. Fase 4 in quattro passi: (a) tabelle, OAuth, cifratura, impostazioni, **anteprima**;
   (b) push; (c) pull e completamenti; (d) ricorrenze e riconciliazione.
   Il push reale parte solo dopo che hai visto l'anteprima.

Un commit per passo sul ramo `alexdev` di ciascun repository; niente push senza tuo ok.
