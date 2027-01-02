# Boxer Index

A private, selective Boxer pedigree index. Go, PostgreSQL and an embedded responsive web interface. One service hosts the UI/API and background indexer; a second service hosts PostgreSQL. There are no external frontend dependencies.

## What is implemented

- Select a Boxer by registered name, registry/registration number, date of birth or existing internal dog ID.
- Independently enable ancestor and offspring traversal. Generation limits are per root; zero means unlimited. Offspring indexing is disabled by default.
- Optionally traverse ancestors of discovered offspring, using the root's ancestor depth setting.
- Upload an authorised JSON or CSV source file. Records go into a **separate source catalogue**. Only selected family branches enter the canonical dog database. Refresh a root after updating its catalogue.
- Configure optional direct public registry lookups or an authorised HTTP adapter. Public registry scraping is opt-in and limited to selected dogs.
- Persistent background jobs: generation-aware work de-duplication, leased claims, up to five attempts with backoff, periodic refreshes and explicit reindexing. Multiple roots can share canonical dogs. Pausing a root or changing its settings invalidates its old run.
- Ancestor refreshes reuse verified lookups across indexing roots. In normal mode, the selected root is always looked up; other ancestors are considered recent for that root's configured refresh interval (168 hours by default). A fully fresh branch is skipped, including its upstream jobs. When only part of a branch is fresh, saved parent links are followed without repeating source requests for fresh dogs. Generation limits, incomplete lookups, changed identity or parent links, changed source settings and new catalogue uploads are respected. Skips are shown in the indexing queue and logs. Existing databases start with an empty success cache after upgrading; subsequent successful ancestor lookups populate it. Offspring indexing is unchanged.
- Optional **Only index missing ancestors** mode per root: skip source lookups (including the selected root) when both parents are already linked, continue through saved links to the configured depth, and look up incomplete pedigrees even if recently searched. This applies to offspring-ancestor traversal too, without changing offspring searches. At the generation boundary incomplete dogs still receive the usual profile-only lookup; no further parents are added.
- **Remove root** on the Indexing roots page deletes only its indexing configuration and associated jobs/manual queries. Dogs, parent/offspring links, registrations, conflicts, source evidence and other roots remain. A removed root stops future indexing; results from an in-flight lookup cannot be committed after removal. The overview lists up to 16 roots without per-root controls.
- Conservative automatic identity resolution, source observations, parentage links, conflict review and cycle checks. Existing canonical dogs remain after indexing is disabled.
- Browser-based root management, search, dog details, parent/offspring links, source evidence, job status and source-backed conflict review.
- HTTP Basic authentication, write-request CSRF protection, Docker secrets, health check, Docker Compose, Swarm/Traefik stack and CI.

## Quick start with Docker Compose

Install Docker with the Compose plugin. Copy the example environment file and replace both passwords with **different**, strong values (use URL-safe letters/digits or hex for the database password).

```sh
cp .env.example .env
# Edit .env (do not commit it).
docker compose up -d --build
```

Open http://localhost:18081 and log in with the configured APP_USER (default admin) and APP_PASSWORD. The local Compose port binds to loopback only. For remote access, use HTTPS with a reverse proxy or VPN; Basic authentication is not encrypted over HTTP.

### Try it with fictional test data

1. Open Data sources and upload `examples/demo.json` with source name `Demo`.
2. Optionally upload `examples/second-source.csv` with source name `Second demo`. These intentionally overlap and contain only fictional dogs.
3. Choose Indexing roots → Index a dog. Enter `Milo of Meadow Court`, registry `DEMO`, registration `001`.
4. Enable ancestors with limit 1, leave offspring off. Within a few seconds the dog and two parents appear. Two source observations attach to Milo if both files are imported.
5. Increase ancestors to unlimited (0). The additional grandparent appears.
6. Enable offspring with limit 1. Juniper appears. Her other parent is not indexed until you enable ancestors of discovered offspring.
7. The unrelated dog stays in the source catalogue and never enters the canonical database.

All data is stored in the named PostgreSQL volume.

## Docker Swarm deployment

The example uses an external `traefik_proxy` overlay. Set `BOXER_HOSTNAME` to your own DNS hostname; the default `boxer-index.example.com` is a documentation placeholder. Change the router labels, network and entry point as needed to match your Traefik configuration. TLS must be configured on Traefik; this stack does not provision certificates. The DB is on a separate internal overlay with no published port.

### Published container images

The included GitHub workflows run tests on pushes and pull requests, then publish
a single multi-platform Linux image (AMD64 and ARM64) to GHCR after successful
checks on the default branch, the optional develop branch, or a v-prefixed tag.

Image: `ghcr.io/steve-n-com/boxer-index`

- Default branch: `latest`, branch name, and full commit SHA (prefixed with `sha-`).
- Develop: `develop` and commit SHA; never replaces `latest` unless develop itself is the default branch.
- Version tags such as `v0.1.0`: `v0.1.0`, `0.1.0` and commit SHA.
- Pull requests: CI only, no publication.

Publishing uses the built-in GitHub Actions token with package write permission;
no additional publishing secret is required. The publish workflow verifies that
the pushed manifest includes both platforms. GHCR may initialize the package as
private; for a private image authenticate Docker to GHCR and pass registry
credentials when deploying to Swarm. Repository and package access are separate
settings. You can manually trigger the Publish Docker images to GHCR workflow
from a supported branch or tag.

The default Swarm image is `ghcr.io/steve-n-com/boxer-index:latest`.
To build independently, use:

```sh
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ghcr.io/steve-n-com/boxer-index:0.1.0 --push .
```

Authenticate to your registry first. For a single-node trial, `docker build -t boxer-index:local .` may suffice if the app is constrained to that node. Swarm does not build images from a stack file.

### Database placement and secrets

Run on a Swarm manager. Pin PostgreSQL to exactly one storage node with a durable local volume (or change the volume to an explicitly supported shared storage driver). The sample is not a highly available database.

```sh
docker node update --label-add boxer-data=true YOUR_DB_NODE
# Create traefik_proxy only if it does not already exist:
# docker network create --driver overlay --attachable traefik_proxy

# Bash: generate secrets without typing passwords into the shell history.
dbpass=$(openssl rand -hex 32)
apppass=$(openssl rand -hex 32)
printf '%s' "$dbpass" | docker secret create boxer_db_password -
printf '%s' "$apppass" | docker secret create boxer_app_password -
# Save apppass securely in your password manager before unsetting.
printf 'Application admin password: %s\n' "$apppass"
unset dbpass apppass

export BOXER_IMAGE=ghcr.io/steve-n-com/boxer-index:latest
# Replace this example hostname with your own DNS hostname.
export BOXER_HOSTNAME=boxer-index.example.com
docker stack deploy --with-registry-auth -c stack.yml boxer
```

The stack connects directly to the bundled `db` service at `postgres://boxer@db:5432/boxer?sslmode=disable`. Both services use the existing `boxer_db_password` secret; the app adds the password to its connection URL internally. No separate database URL secret is needed. When upgrading an existing deployment, keep the current database password and volume, and deploy the updated stack with an image containing this change. The old `boxer_database_url` secret can be removed once no services use it.

Alternatively use Portainer: create the external secrets, label the DB node, paste/upload `stack.yml`, set `BOXER_IMAGE` to the desired published image tag and `BOXER_HOSTNAME` to your DNS hostname in the stack environment variables, and deploy. Open your configured HTTPS hostname and log in as admin.

PostgreSQL uses `sslmode=disable` inside the isolated database overlay in these examples. For stricter network confidentiality, use encrypted overlay networking and/or configure PostgreSQL TLS with a verified certificate and update DATABASE_URL. Only deploy on a trusted network; the app is authenticated but designed for one private administrator, not multi-tenant use.

The stack uses stop-first updates, one app replica and one DB replica. The worker uses database claims and application transaction locks, but no production multi-replica stress test is included. Back up the DB volume regularly and verify restoration. For example, on the DB node, dump the database without a pseudo-terminal:

```sh
docker exec <postgres-container> pg_dump -U boxer -d boxer -Fc > boxer.dump
```

Use a new/empty database to test restoring the dump with pg_restore. Retain secret values separately. Rotating a database secret also requires changing the PostgreSQL role password; replacing a secret alone does not change a password in an existing volume.

## Operational logging

Both services emit timestamped, levelled, structured key=value logs on standard output, available in Portainer or Docker service logs. The default `INFO` level records application and database startup, enabled sources, indexing root changes, scheduled runs, job IDs/directions, candidate counts, identity/relationship conflicts, public registry requests, Chromium actions, result counts, request gaps/backoffs, errors, and browser process/session lifecycle. Source warnings are logged even if the worker completes using other sources.

Set `LOG_LEVEL=DEBUG` for the application and `REGISTRY_BROWSER_LOG_LEVEL=DEBUG` for the isolated Chromium service in the Compose or Swarm environment, then redeploy. `WARN` and `ERROR` reduce verbosity. DEBUG includes source-gate waits, parent/offspring internal IDs, API reads, HTTP relay metadata and Chromium commands, but not raw CDP payloads or Runtime.evaluate polling. Successful health checks are deliberately quiet. At INFO and DEBUG, search values, profile URLs, headers, credentials, imported contents and raw Chromium stderr are not logged. Browser-process sessions use a local session sequence; application events use job, root and internal dog IDs. Chromium performs no external network requests in the isolated service; HTTP relay activity appears in the application log.

For outbound HTTP diagnostics, set `LOG_LEVEL=TRACE` (and optionally `REGISTRY_BROWSER_LOG_LEVEL=TRACE`) and redeploy. TRACE includes DEBUG events plus paired outbound request/response events with a request ID, source, transport, method, origin, sanitised endpoint path, query-presence indicator, status, content type/length, response-header latency and Retry-After delay. This covers direct public registry lookups, the authorised API, and HTTP requests relayed for isolated Chromium. No outbound request bodies or successful response bodies are logged. HTTP 4xx/5xx errors may log a textual preview of at most 2,048 bytes; the preview is read from at most 2,049 bytes, with a truncation flag, and those bytes are replayed unchanged to the original caller. Binary, unsupported/encoded content and incomplete JSON previews are omitted; HTML previews contain visible text rather than markup, and JSON retains only diagnostic fields. Known request/response credentials, query/form values and unknown path segments are redacted; arbitrary remote errors can still contain unexpected sensitive information, so enable TRACE temporarily and review logs before sharing. URLs/query values, cookies, headers and raw CDP payloads are not dumped. Native Chromium without the isolated HTTP relay logs only request/response metadata: CDP does not provide bounded response-body retrieval. The isolated browser container does not itself make outbound HTTP requests; its HTTP diagnostics appear in the app logs.


For a stack named `boxer-index`:

```sh
docker service logs --follow --timestamps boxer-index_app
docker service logs --follow --timestamps boxer-index_registry-browser
```

For local Compose:

```sh
docker compose logs -f app registry-browser
```

Logs are kept by your Docker logging driver; rotate/retain them according to your host logging policy. Logging does not change request delays, indexing limits or browser isolation.


## Source import formats

A JSON file may contain a single dog object or an array of records:

```json
[
  {
    "id": "source-123",
    "name": "Example Boxer",
    "registry": "NHSB",
    "registration": "1234567",
    "dob": "2021-08-15",
    "sex": "M",
    "colour": "Brindle",
    "url": "https://example.invalid/record/123",
    "sire": {"id":"source-456","name":"Example Sire","registry":"NHSB","registration":"2345678","sex":"M"},
    "dam": {"id":"source-789","name":"Example Dam","registry":"NHSB","registration":"3456789","sex":"F"}
  }
]
```

Each record needs a name; a parent needs a name and preferably its actual stable source ID or registry + registration. Other fields are optional. Dates use YYYY-MM-DD. Sex is M, F or empty. Registry and registration must be supplied together. Supply actual source IDs whenever known. File imports generate a deterministic local ID for a missing or blank record ID, preferring registry + registration, then normalized name + date of birth. If neither is available, the ID is a fingerprint of all supplied record fields (it changes if those sparse facts are edited). Local IDs are not official registration numbers or proof of a dog's identity. No IDs are invented for parent references. Identical records imported under the same source name reuse their generated IDs; changing the identity fields can generate a different catalogue record, so use a stable explicit ID for updates in that case. Existing explicit IDs are preserved. Import one source under a stable source name; source ID uniqueness is scoped to the source. The UI reports generated IDs and invalid JSON or validation errors by record and field where possible.

CSV uses `id,name,registry,registration,dob,sex,colour,url` (only the `name` column is required) and optional `sire_id,sire_name,sire_registry,sire_registration,sire_dob,sire_sex,dam_id,dam_name,dam_registry,dam_registration,dam_dob,dam_sex` columns. See the included samples. Uploads are incremental upserts, not replacement snapshots; deleted source rows are not inferred. JSON/CSV are implemented; PDF/OCR, Excel and OPSX are not yet implemented. Use an authorised conversion to CSV first. Upload limit: 20 MiB JSON body, 50,000 rows, smaller batches recommended. The source catalogue stores the uploaded source data locally, including unselected dogs, in order to support lookups; it is excluded from canonical dog listings. If even local staging of unrelated dogs is undesirable, use a curated file or the remote adapter instead.

### Manual registry queries

A failed automatic lookup at **Centrale Canine**, **AFBoxer** (stud/litter/mating or exhibitions), or **CEDIA** creates a task in **Manual queries**, accessible from the navigation and indexing queue. Normal zero-result searches do not create tasks. A pending task suppresses repeat automatic lookups for the same root, dog, direction and source; other sources continue with the existing pacing, permission rules and cooldowns. Tasks are deduplicated per indexing context and retained across scheduled runs; when the current job encounters an existing pending task, it rebinds the task to the current run. The manual query list and navigation count group all pending requests for the same canonical dog and registry into a single query, even across indexing roots and directions. The original task rows retain their root, run, depth and direction, so a single import schedules eligible follow-up work for each current root within its own generation limits. Existing duplicate rows are automatically grouped without deleting evidence or requiring a data migration. The manual queue and navigation count hide groups where every request is already covered by the current canonical database: ancestor requests with both direct parents indexed, or profile-only/generation-boundary requests with an indexed birth date, sex and a registration or source observation. A known sire and dam cover both ancestor and offspring-ancestor requests even if the dog has unresolved conflicts; review any disagreements on **Review conflicts**. Profile-only or generation-boundary requests with insufficient or conflicting evidence can still remain visible. Eligible offspring lookups are not hidden just because some children are known. **Show already covered queries** reveals the retained requests for optional additional evidence. Coverage is recalculated from current data, so a newly missing parent makes the ancestor task visible again. By default mixed groups display only their actionable directions and failure reasons; **Show already covered queries** reveals the covered directions too. Both paste fields remain available for optional evidence. When the outstanding actionable sections have been completed, the normal review returns to the manual query list without deleting unsupplied covered requests. This changes neither automated indexing nor request delays. Completing a Centrale Canine paste finishes only the supplied sections (pedigree for ancestor requests, descendants for offspring requests); other sections remain pending. Dismissing a query dismisses all of its pending requests. Dismiss or complete a task to remove it from the pending list; a subsequent scheduled run may discover a new failure.

1. Open a task, copy the dog's name or LOF number, and follow the registry link in your own browser. If a failed profile or catalogue is known, the application provides that actual URL first. Use ordinary authorised browsing only; do not bypass site access restrictions.
2. Copy the complete visible dog profile or named pedigree table (Ctrl+A, Ctrl+C). Centrale Canine plain text supports the full 3- or 5-generation chart with repeated labels; LOF numbers are optional in every generation; explicit missing slots are preserved. Unreadable or incomplete generations and branches behind unknown parents are omitted with warnings, while reliable complete generations and verified direct-parent labels remain available. Contradictory parent labels are not guessed. Only ancestors within the configured generation limit on ancestor tasks are saved. Paste the actual profile/catalogue URL and the visible content into the task. Rich clipboard HTML is used for parsing tables when available; the server also accepts plain text with explicit labels or tab-separated table cells.
3. Preview the extracted records. Confirm only if the identity and relationships are correct. The raw clipboard content is not persisted, rendered or executed; only recognized pedigree facts and public source URLs are stored. No outbound request is made by the paste operation.
4. For Centrale Canine, paste the Pedigree and Descendance tabs into their separate fields using the same profile URL. Manual imports accept both `https://www.centrale-canine.fr/lofselect/chien/<name>-<id>` (including the legacy short route) and `https://www.centrale-canine.fr/lofselect/chien-ws/<id>` with a numeric ID. Numeric URLs are retained as source links, not converted into guessed slugs; identity verification is still required. Either field can be left blank; both can be previewed and saved together, and verified identity evidence from the pedigree verifies the descendants without a separate save. If one field cannot be parsed or verified, the independently verified field can still be saved; the rejected field is retained for correction, and the task stays pending. Paste further descendant pages with **Complete this task after saving** unchecked. Copy the entire displayed page with named puppy cards and the health summary below them. If the selected dog’s sex is missing from the database and plain-text paste, the form can use an explicit sex icon copied as rich HTML or let you confirm Male (sire) or Female (dam). Conflicting sex information is rejected; sex is never guessed from a name or registration number. The parser reads the puppies’ LOF numbers, birth dates and colours, converts French month names to ISO dates, and uses an exact, unique matching litter date to attach the other parent. If two litters share the date, it leaves the other parent unassigned and shows a warning. A provisional partner identity is scoped to the particular litter; no profile ID is guessed. Page counts warn about missing pages. The litter counts and health table alone cannot identify offspring. Grouped or unfamiliar layouts without identifiable named records are rejected; do not guess missing registrations or names. For AFBoxer, copy the labelled stud/litter/mating listing or an actual exhibition result page. CEDIA requires a Boxer-specific catalogue page. Unnamed puppy counts do not create dogs.
5. Saving uses the same canonical identity resolution, conflict review, cycle checks, source-link handling and generation limits as automatic indexing. Only selected evidence is saved; new verified relatives are queued according to the current root settings. Explicitly pasted data in the opposite direction is imported once, without starting automatic indexing in that direction. On any existing dog page, **Add manual query data** opens a standalone form with a source selector; it imports only supplied facts, even if the dog has no indexing root or failed task, without creating or changing any indexing jobs. Unverified offspring links go to conflict review. A cancelled or superseded indexing run cannot be modified by a stale task.

For foreign dogs (shown as Étranger) without a French LOF number and sufficient birth-date evidence, a full recognizable Boxer profile with the exact selected dog name can be linked after the user checks the existing permission/identity confirmation box. The preview warns that the link relies on manual confirmation; no LOF number or date is invented. Contradictory identities are still rejected, and a profile ID linked to another dog cannot be claimed by manual confirmation. The same confirmation applies to a full Descendance page, but a table-only paste still requires a verified profile.

Manual parsing is experimental and recognizes the same published field labels and table layouts as the existing adapters. If a site's layout differs, select the relevant visible table or profile section; an unrecognized page is rejected rather than fabricated. This fallback does not require the registry-browser service, add external requests or alter request delays. The application does not solve access challenges or submit the user's clipboard data to external services.

### Source links and filenames

The dog detail page includes **Source links and files** next to the original source evidence. The browser sends the uploaded filename (not the local path) with each JSON or CSV import. The catalogue retains filenames for each source record, including repeated imports from different files; indexing copies them to each matching canonical dog. API clients may include the optional `filename` field in the `/api/import` JSON body. Filename entries are plain text, not server-side file links.

The `url` field in JSON or CSV is the original online record URL and is shown as a clickable link alongside any uploaded filename. Only absolute HTTP(S) links without embedded login credentials are shown; supply shareable links without secret query parameters. If an authorised API response has no usable record URL, the actual search/offspring endpoint with dog lookup parameters is saved as a labelled API lookup link (it may require access to the adapter). Configured API query parameters and bearer tokens are not copied into fallback links. Evidence attached to a parent from another dog's record is labelled as a sire/dam reference, not a direct record. Multiple sources are preserved without changing identity matching or generation limits.

The database upgrade automatically retains existing observation URLs. Older uploads did not record filenames, so those cannot be recovered automatically: reimport the original file under the same source name and IDs, then refresh indexing. The source catalogue and existing observations remain intact.

## Direct public registry lookups

The **Data sources** page lists the known Boxer databases and the current support status. Public HTML and Chromium adapters are included; none is enabled by default. Review the provider's current terms and obtain permission for automated retrieval before enabling it. Public visibility or private use does not by itself establish authorisation.

For Docker Swarm/Portainer or Compose, set the stack environment variable:

```dotenv
PUBLIC_REGISTRIES=boxeren,boxer-klubben,dutch-dog-data
```

Set just one identifier to enable only that provider, or leave empty to disable all direct scraping. Redeploy, then add or refresh an indexing root. Existing uploads and the authorised HTTP connector continue to work. Scraped records pass through the same identity checks and selected generation limits; source links use the actual registry dog page. Only the dog identification and lineage fields are retained.

When offspring indexing is enabled, every configured provider is searched, not just the first one with results. After a successful identity resolution, providers that did not find a verified match can be retried once with the newly confirmed registration or birth date in the same job. Providers reporting a failed request are not retried immediately. The indexing queue reports candidate counts, unique linked offspring and source-specific outcomes; partial results and source warnings remain visible. An optional API failure does not block the independently paced public registries. All records must still pass identity and parent verification and normal deduplication. No generation limit or request delay is bypassed.

Boxeren, Danish Boxer-klubben, Dutch Dog Data, Breed Archive, Pedigree Online, Centrale Canine, AFBoxer and the Northern Boxer Club can contribute identifiable offspring when their supported public interfaces return them. Chiens de France, IBC public listings, Munich public offers and the UK Breed Council Heart List currently supply profile or parent evidence only: these pages do not provide a verified individual offspring enumeration. Unnamed puppies, unrelated recommendations, member-only registries and sources requiring authorisation are not treated as an offspring database.

| Source | Direct support |
| --- | --- |
| [Boxeren.dk](https://database.boxeren.dk/search.php) | Exact-name search (including v.d./van de variants with corroborating birth date), known profile IDs, direct parents and direct offspring |
| [Boxer-klubben](https://www.boxer-klubben.dk/boxer/avlsdatabase/default.asp) | Targeted registration lookup, linked parents and linked offspring from the public Afkom section; name-only lookup not implemented |
| [Dutch Dog Data](https://www.dutchdogdata.nl/home) | Automatic registration/name search, linked parents and listed offspring; optional direct profile URL |
| [The Breed Archive — Boxer](https://boxer.breedarchive.com/home/index) | Experimental Chromium name/registration search, linked parents and independently verified offspring; written permission required by the [terms of use](https://boxer.breedarchive.com/home/termsofuse). Live DOM unverified. |
| [Pedigree Database](https://www.pedigreedatabase.com/poodle/terms_of_service.html) | Not scraped: written permission required for copying pedigree collections |
| [Pedigree Online](https://dogs.pedigreeonline.com/breeds/boxer) | Experimental Chromium search, parents and offspring; written permission required by [terms of use](https://dogs.pedigreeonline.com/terms). Live interface not yet verified. |
| [Chiens de France](https://www.chiens-de-france.com/chiens) | Experimental central name search, known Boxer profile URLs and direct parents; permission required; offspring listing unverified |
| [Association Française du Boxer](https://www.afboxer.com/) | Experimental public stud, litter and mating lists; name/LOF matching, direct parents and verified identifiable children; permission required |
| [Centrale Canine — LOF Select](https://www.centrale-canine.fr/lofselect) | Experimental Chromium name/LOF search, direct parents and descendants; permission required; live DOM unverified |
| [Internationaler Boxer-Club (IBC)](https://ibc-boxerclub.de/deckruedenkatalog-deutscher-boxer.html) | Public stud and breeding listings, explicit registration/name matching and direct parents; permission required |
| [Boxer-Klub München — public offers](https://www.bk-muenchen.de/offerten/) | Experimental current litter parent-name evidence; permission required, not the ZISonline member database |
| [Northern Boxer Club — UK CC Records](https://thenorthernboxerclub.co.uk/cc-records/index.html) | Chromium name lookup, linked parents and identifiable show-record offspring, including bounded result pagination; permission required |
| [UK Boxer Breed Council — Heart List](https://www.boxerbreedcouncil.co.uk/heartlist.html) | Chromium name lookup and linked dog identities; permission required |
| [Pedigree-database.com](https://pedigree-database.com/boxer) | Not implemented: interface and permission unverified |
| [ZISonline](https://www.bk-muenchen.de/zucht/zisonline/) and [BOL](https://www.boxerclubitalia.it/?Area_Soci___BOL=) | Subscription/member access; use authorised exports or adapters |

**The Breed Archive (Boxer)** is experimental and disabled by default. Its terms prohibit automated access; private use alone is not authorization. Obtain written permission from the archive operator ([contact](https://boxer.breedarchive.com/home/contact)) before adding `breed-archive` to `PUBLIC_REGISTRIES` and setting `BREED_ARCHIVE_AUTHORISED=true`. No live automated access was performed when developing this adapter. It uses the existing internal `registry-browser` Chromium service, fixed Boxer-only origin and robots rules, a separate persisted cooldown gate, and the same configured delay/backoff. It discovers a visible public search form, tries registration then name, and accepts an optional verified Boxer profile URL in the root configuration. Known source UUIDs bypass search; a changed readable slug does not create another canonical dog. Only full dates and explicitly identified national registration numbers are imported; year-only birth dates and unqualified registration numbers are deliberately not invented or credited to a guessed registry. Direct labelled parents are followed, and a dog listed in **Matings and offspring** is linked as offspring only when its own profile identifies the selected dog as its parent. Bounded follow-up requests return verified partial results with an explicit incomplete warning for larger or unrecognised listings. Unknown search controls, inaccessible pages, incomplete/paginated results and unverified relationships fail closed. Offline semantic HTML fixtures cover the public field labels, but the live interface remains unverified pending authorised access. Authorised files can still be imported via Data Sources.

Pedigree Online is experimental and disabled by default. Its terms restrict automated acquisition; private use does not by itself authorise programmatic retrieval. Contact [Pedigree Online support](https://dogs.pedigreeonline.com/contact) for written permission or an approved data feed/export. Only after written permission, add `pedigree-online` to `PUBLIC_REGISTRIES` and set `PEDIGREE_ONLINE_AUTHORISED=true`. It reuses the Dutch Dog Data Chromium service and the same configured delay and backoff (separate persistent provider gate). It attempts an explicitly labelled registration search, then name search; known profile IDs bypass search. It follows explicitly labelled direct parents and the selected dog's own offspring link only. The site’s live search, profile and offspring markup could not be inspected with Chromium during implementation: tests describe a fictional semantic HTML contract, not a verified live layout. Unknown controls, incomplete or paginated results, unlabeled parents and unrecognised offspring links stop the lookup rather than guessing. Registration-only search is unavailable if no labelled registration input is present. Do not rely on this adapter until verified against authorised live pages. Authorised exports remain supported using the source name `pedigree-online` and real profile URLs.

Chiens de France publishes individual dog profiles on its central directory and on breeder subdomains. The experimental adapter contacts only `https://www.chiens-de-france.com`, using the direct `/chien/<id>` profile and the ordinary `/chiens` directory. Add `chiens-de-france` to `PUBLIC_REGISTRIES` and set `CHIENS_DE_FRANCE_AUTHORISED=true` only after obtaining permission consistent with its [legal notice](https://www.chiens-de-france.com/legal). The name search uses the shared isolated Chromium service; the direct HTML profile request uses the same robots rules and independent persistent pacing/backoff gate. In the root dialog, an optional central profile URL or Boxer breeder profile URL can establish a verified identity anchor and bypass search. Breeder subdomain URLs are mapped to their numeric central profile IDs; no request is sent to the supplied subdomain. Explicit parent roles and profile links are imported when recognised; name-only parents are kept as unconfirmed references. LOF registration, sex, exact birth date (where explicitly published), colour and source URLs are retained. The other-dogs recommendations are never considered offspring. Direct registration-only search and offspring enumeration have not been verified. Search control/result layout and profile DOM are experimental: public page text was inspected, but the live browser form/DOM was not verified. Unknown page structures fail closed.

Centrale Canine operates the official French LOF Select database. Its [user guide](https://www.centrale-canine.fr/lofselect/articles/lof-select-en-pratique) documents the pedigree and descendants panels, and its [public search](https://www.centrale-canine.fr/lofselect/recherche-chien) has separate name and identifier tabs. Add `centrale-canine` to `PUBLIC_REGISTRIES` and set `CENTRALE_CANINE_AUTHORISED=true` only after obtaining permission for automated retrieval. The experimental adapter uses the existing isolated Chromium service, opens the public search form, searches a known LOF number first and falls back to the name after a recognized empty/no-compatible-result search. Known linked profiles and verified optional profile URL hints in the root dialog bypass search. LOF Select profile URLs use `https://www.centrale-canine.fr/lofselect/chien/<name>-<id>`; the older `/chien/<name>-<id>` route is accepted as an alias and normalized to the same source identity and canonical URL. Only the explicit Père/Mère labels in the identity summary are interpreted as direct parents. The visible Descendance panel is opened only for an eligible downward-indexing job; the selected dog's profile and its visible descendant panel must be recognized. Counted descendant tables are traversed via their visible next-page or load-more controls, retaining verified results even when a later page fails. When a litter or card layout cannot be parsed as a counted table, linked dog profiles are checked individually for an explicit direct sire/dam source ID or matching LOF registration; a mate or other unrelated dog is not imported as a child. Missing or inconsistent totals are reported as incomplete, rather than as zero offspring. Unlinked offspring with an explicit LOF number retain the parent profile as source evidence and are searched in later jobs. The exact registration suffix published by the provider is retained; differing LOF representations are not silently treated as identical. Each action uses the same configured delay and backoff as Dutch Dog Data, with its own PostgreSQL gate. Public indexed page text and official user guidance were inspected; the live JavaScript DOM was unavailable during development. Search results and descendant panel parsing use fictional semantic fixtures and are not confirmed against live pages. Unrecognized form controls, incomplete directory results, and conflicting identities fail closed; verified children from incomplete descendant searches are retained. Authorized JSON/CSV imports remain supported.

AFBoxer is a supplemental source, not a complete registry. After obtaining permission, add `afboxer` to `PUBLIC_REGISTRIES` and set `AFBOXER_AUTHORISED=true`. The paced direct HTML adapter reads the public [stud directory](https://www.afboxer.com/Repertoire-Etalons/affiche_etalons.php), [born litters](https://www.afboxer.com/Chiots/affiche_portee.php?type=portee) and [declared matings](https://www.afboxer.com/Chiots/affiche_portee.php?type=saillie), caches only parsed dog facts in memory for 15 minutes and selects only records relevant to each indexing job. It uses its own persistent PostgreSQL request gate, existing robots checks, backoff and request delay settings. Chromium is not required. Explicit LOF numbers (and bare numbers from the LOF-searchable stud directory) are retained; bare numbers from litter listings are not assumed to be LOF unless corroborated by the same named dog's known LOF. Registration suffixes are not silently discarded. Named, explicitly labelled parents may be indexed; offspring require an explicit parent number/source identity or other strong identity evidence. Unnamed puppies, expected puppies, litter IDs, human contact details, owner data and chip numbers are not imported. The login-only member database is not accessed. Indexed page text was inspected, but the live HTML DOM was not verified; parser tests use fictional fixtures, and unfamiliar layouts fail closed. Page URLs remain available as evidence in the UI. Health and title tokens are stripped from names, not stored as new fields (the existing dog schema does not model these).


### German and British sources

The four additional providers are individually opt-in. Confirm that automated retrieval is permitted by each operator before enabling its authorization flag. They use independent persistent PostgreSQL request gates, the existing conservative request delays, robots checks, backoff and DEBUG/TRACE logging. No credentials, protected member sites or undocumented endpoints are used.

| `PUBLIC_REGISTRIES` identifier | Additional environment variable |
| --- | --- |
| `ibc` | `IBC_AUTHORISED=true` |
| `boxer-klub-muenchen` | `BOXER_KLUB_MUENCHEN_AUTHORISED=true` |
| `northern-boxer-club` | `NORTHERN_BOXER_CLUB_AUTHORISED=true` |
| `uk-boxer-breed-council` | `UK_BOXER_BREED_COUNCIL_AUTHORISED=true` |

- **IBC** reads the public stud catalogue and, when needed, the public breeding announcements. Published profile links, explicitly labelled V/M parent names, birth dates and explicit DBZB/DZB or VDH registration numbers are retained. Bare catalogue numbers are not assumed to be a particular registry. Matings and litter counts are not individual dogs. The stud catalogue does not provide verified identified offspring.
- **Munich** reads the public offers directory and at most eight current, same-origin offer detail pages. It keeps only explicitly labelled father/mother dog identities as source observations, not the litter date as their DOB, unnamed puppies or breeder details. Offer pages may not include registration numbers or ancestor links; coverage is limited and name-only observations cannot override established identities. The current public mating announcements are PDF-only and are not automatically parsed; authorised PDF data can be converted to the existing CSV import format. ZISonline is not accessed.
- **Northern Boxer Club** uses the visible Dogs name filter and Sire/Dam filters in the Results tab. It matches exact names and linked numeric show-dog IDs, retains direct labelled parents and date of birth, and uses the selected dog's explicit parent link to identify offspring in show records (not all offspring). Champion numbers are not Kennel Club registration numbers. Multiple matching identities and paginated/incomplete results are rejected, not crawled. Detail links use the published dog query parameter.
- **UK Boxer Breed Council** uses the visible Heart List name search. It records only the registered name, sex and linked dog identity; it does not store scores, test dates or owner information. The actual published Northern Boxer Club detail URL is stored as evidence. It does not navigate there from this adapter, and does not provide independent ancestry/offspring. When both UK sources independently publish the identical linked show-dog ID and compatible name/sex, they can be deduplicated without assuming that a separate pedigree ID is a show-dog ID.

German listing metadata is cached in memory for 30 minutes. Only selected family records reach the canonical database. The IBC catalogue and UK search controls were inspected in a live browser, with a single targeted UK name search; Munich offer labels were inspected via publicly indexed page text. Tests use fictional fixtures, not a bulk copy of external databases. The actual isolated relay and all UK offspring search paths still require authorised live validation; unrecognised pages stop the lookup. No new browser service or external network access is required. The job lease is now 30 minutes to accommodate the additional independently paced providers.

### Working-Dog

[Working-Dog](https://en.working-dog.com/) is a supplementary community pedigree database with moderated dog identities, declared parent links and first/second studbook numbers. Its [support documentation](https://working-dog.zendesk.com/hc/en-gb/articles/39320457104018-Adding-a-dog) describes the fields; [duplicate-entry guidance](https://working-dog.zendesk.com/hc/en-gb/articles/39730252545682-Avoiding-duplicate-dogs) confirms name and studbook search.

Automated access could not be verified and the research crawler was denied by robots policy. Contact service@working-dog.com for permission or an approved export/API. **Only after obtaining permission**, add `working-dog` to `PUBLIC_REGISTRIES` and set `WORKING_DOG_AUTHORISED=true`. The app uses the existing internal Chromium service, fixed English-language origin, robots checks, persistent provider gate, delays, backoff and TRACE settings. No login, CAPTCHA handling, alternate-origin fallback, undocumented API or wildcard crawl is attempted. A robots denial remains effective even with the authorisation flag.

The experimental adapter discovers the ordinary visible public dog-search link, attempts up to two known studbook numbers and then the name, follows up to two compatible result profiles, and requires a recognised Boxer identity and explicit direct parent roles. The root editor optionally accepts a published `https://en.working-dog.com/dogs-details/<id>/<name>` profile URL (also accepts the provider's www/bare hostname as a hint and uses the fixed English origin); known profile links bypass name search. A numeric Working-Dog ID remains the same identity across slug changes and both registration observations. Two distinctly published studbook registrations are stored as separate source observations of that dog, preserving the existing conflict and deduplication rules. Profile URLs remain available in the UI. Owner/breeder details and chip numbers are not imported.

Only a selected verified profile's visible, explicitly labelled offspring panel is used, only for downward indexing. It must contain a complete counted Boxer results table; unknown or paginated lists stop with a warning instead of attaching unrelated dogs. Children with other breeds or unverified links are not indexed. The live search, profile markup and offspring panel have not been verified; tests use fictional semantic fixtures and the Swarm smoke test exercises the real browser against a local fixture. If authorised live pages use different controls, the adapter may need adjustments. The existing authorised CSV/JSON import remains available, retaining filenames and profile links.

### Additional French exhibition catalogues

These supplemental sources are disabled by default. Obtain permission for automated access first; they do not represent complete registries or all registered offspring. Each enabled source accepts up to eight comma-separated selected public catalogue URLs in its environment variable. CEDIA and AFBoxer also accept explicitly selected annual index pages (see below); SCC Expo still requires at least one catalogue URL. No login-only area, PDF, or undocumented API is crawled.

| Source ID in `PUBLIC_REGISTRIES` | Permission | Selected URLs |
| --- | --- | --- |
| `cedia` | `CEDIA_AUTHORISED=true` | `CEDIA_CATALOGUES` |
| `afboxer-exhibitions` | `AFBOXER_AUTHORISED=true` | `AFBOXER_EXHIBITION_CATALOGUES` |
| `scc-expo` | `SCC_EXPO_AUTHORISED=true` | `SCC_EXPO_CATALOGUES` |

- **CEDIA:** use public [fawn Boxer results](https://www.cedia.fr/default.asp?Annee=2026&ChoixMenu=DetailRes&CodeExpoRes=7426&ID_raceRes=21111&TypeExpoRes=CYNO) or the corresponding brindle results (race ID 21121). Only Boxer-specific result URLs with explicit show ID are accepted. Name, exact registration, sex, birth date, colour, and sire/dam names can be parsed. The ordinary CSV importer also accepts authorised mapped French-header exports with `race;nom du chien;LOF;date de naissance;sexe;père;mère` (UTF-8, semicolon or comma). The actual native export header has not been verified; rename columns as needed. Standard Boxer Index CSV/JSON remains supported. Local imports retain filenames.
- **AFBoxer exhibitions:** choose HTML result pages from the [historical exhibition archive](https://www.afboxer.com/Expositions/expos.php), for example the [2026 national exhibition](https://www.afboxer.com/Catalogue/resultats.php?supok=225). Uses the same persistent pacing gate and authorisation as the existing AFBoxer stud/litter adapter; enable the two independently. PDF-only archive entries require an authorised converted import.
- **SCC Expo:** select a public [electronic catalogue](https://www.sccexpo.fr/fr-FR/Home/Catalog/) URL such as `https://www.sccexpo.fr/fr-FR/Home/Ecatalog?day=1&idMani=894`, or individual public `/fr-FR/Home/EcatalogSubject?catalogId=...&day=...&idMani=...` profile URLs. Uses the existing isolated Chromium relay. For catalogue pages, only visible published dog-profile links mentioning the requested name or registration are followed, up to four per lookup. If the event catalogue does not expose those links or parent names, configure individual public profiles instead. No global name/LOF search or complete offspring listing is established.

#### Historical exhibition discovery and independent breeders

After obtaining permission, configure selected public archive indexes instead of manually listing every show. For example (combine with your other enabled registries):

```dotenv
PUBLIC_REGISTRIES=cedia,afboxer,afboxer-exhibitions,breeder-archives
CEDIA_AUTHORISED=true
CEDIA_ARCHIVES=https://cedia.fr/default.asp?Annee=2025&ChoixMenu=Resultats&FiltreDepart=Race&ID_race=21111,https://cedia.fr/default.asp?Annee=2025&ChoixMenu=Resultats&FiltreDepart=Race&ID_race=21121
AFBOXER_AUTHORISED=true
AFBOXER_EXHIBITION_ARCHIVES=https://www.afboxer.com/Expositions/resultats-expos-2024.html
AFBOXER_LITTER_CATALOGUES=https://www.afboxer.com/Chiots/affiche_portee_NE.php
BREEDER_ARCHIVES_AUTHORISED=true
BREEDER_ARCHIVES='[{"url":"https://www.contilia.com/breeding/breeding.htm","format":"contilia","affix":"con Tilia"}]'
```

- **CEDIA:** select up to eight Boxer-specific annual indexes, using the actual published URLs for fawn (21111), brindle (21121) or white (21131). Only valid linked Boxer-specific HTML results are followed; no guessed event IDs.
- **AFBoxer:** select up to eight actual annual results pages, from the historical exhibition index. Only linked HTML catalogue results are supported. Up to five explicitly configured regional litter/mating pages supplement the national stud/litter/mating pages. These are current announcements, not a complete historical named-puppy registry. Unnamed puppy counts are never treated as dogs; older named data from authorised files can be imported with the existing CSV/JSON importer.
- **Independent breeder archives:** enter up to eight expressly authorised public pages, using the `contilia` format for its specific breeding history or `table` for explicitly headed tables of registered-name, DOB and parent fields (column names `Name`, `DOB`, `Sire`, `Dam`, optionally `Sex`, `Registration`, `Sire DOB`, `Dam DOB`, `Sire Registration`, `Dam Registration`). The con Tilia parser uses the breeder's named litter entries and configured affix, never derives puppy sex from counts, and skips ambiguous/unsupported historical blocks. A uniquely named earlier puppy from that same kennel archive can identify a parent in a later litter by its recorded DOB. Other name-only relationships go to conflict review. Arbitrary layouts require a dedicated parser or local import; there is no general web search or automatic external-link following.

Archive indexes are cached for 24 hours; up to four additional uncached historical event pages are fetched per lookup, with a combined limit of 256 linked events. Cached records are reused (seven days for discovered events), and incomplete coverage is reported in the queue until later jobs/refreshes expand it. These caches are process-local, not a bulk database import; only selected dog and verified relatives reach PostgreSQL. Independent archives share one new persistent pacing gate; the AFBoxer sources still share their original gate. Every request obeys the existing delay, robots and cooldown rules. Breeder destinations must be public HTTPS, with DNS/address checks, no redirects and no requests to Chiens de France or Centrale Canine through this adapter. The parsers are experimental; site markup may require adjustment.

Explicit HTML catalogue facts are cached for 15 minutes (SCC Expo catalogue results are scoped to the search identity). Only records relevant to the selected dog and eligible offspring reach the indexing worker. Explicit numbered or otherwise verified parents can establish offspring; name-only relationships are candidates for conflict review, even when the parent did not compete at that event, and are not automatically attached. Multiple agreeing records retain their real show/profile links in the UI. No chip, owner or breeder information is stored. Changing the configured URLs invalidates ancestor-cache scope. Each source shares the configured HTTP/Chromium delay, robots rules, cooldown and 180-second lookup budget; AFBoxer exhibition traffic shares the original AFBoxer gate. All three are experimental: publicly indexed page text and SCC Expo's client-side template were inspected; live browser rendering and native export formats have not been verified. Tests use fictional HTML and rendered-text fixtures.

Dutch Dog Data searches automatically using the known NHSB registration (or another known registry and number), then the registered name if needed. Exact compatible results only are followed; ambiguous or paginated result sets are not guessed or crawled. A direct profile URL remains optional for resolving ambiguous cases. Existing numeric profile IDs bypass search. Parent links are followed automatically within the ancestor limit. Offspring listed by registration are searched automatically when their indexing jobs run, with the original parent listing and the subsequently found individual profile retained as source evidence.

Dutch Dog Data uses its ordinary JavaScript-enabled public search form through Chromium. Compose and Swarm start a dedicated `registry-browser` service on a private, internal network. Only Boxer Index joins that network; the browser has no database access, secrets, published ports, host mounts or direct internet access. The service runs as UID 65532, with all Linux capabilities dropped, a read-only root filesystem and temporary storage. The application fulfils approved same-origin browser requests through its fixed-origin HTTP client, including the robots checks, backoff and shared pacing gate. Browser assets required for one page render load as part of that navigation; separate searches and detail-page retrievals retain the configured delay.

Docker Swarm cannot configure Chromium's recommended custom user-namespace seccomp profile through the standard stack service options. Therefore the isolated browser service runs Chromium with its internal sandbox disabled, relying on the separate constrained container boundary. This is a deliberate trade-off; do not attach the browser to the database, proxy or external networks, publish its private debugging port, add privileges, or mount secrets. The main application container does not disable Chromium's sandbox. Direct non-Docker execution (without `DUTCH_BROWSER_ADDR`) continues to require a working sandboxed Chromium or Chrome. No additional stack environment variable is required; set `REGISTRY_BROWSER_REPLICAS=0` if no Chromium registry is enabled and the isolated service is unnecessary. The CI smoke test exercises the real browser in a Swarm service against a fictional local registry, with no external registry requests.

The direct adapters use fixed HTTPS origins, no login, no cross-origin redirects, no identity rotation, and no bulk or wildcard crawl. Existing registry markup was inspected in December 2026; the experimental Pedigree Online interface has not been verified. Parser tests use fictional HTML fixtures. Actual automated access from a deployed instance still needs verification, including current robots.txt. A missing robots.txt (404) is accepted; access denial, unexpected content and failed retrieval stop that lookup. Robots rules are cached for 24 hours; matching disallow rules prevent access and declared crawl-delay increases the request cooldown. Each registry has an independent PostgreSQL-backed pacing gate (the two AFBoxer adapters share one gate), with the same configured delay and backoff as the HTTP adapter. Each provider is bounded to 75 seconds per job (100 seconds for most Chromium registries, 180 seconds for LOF Select, AFBoxer and the longer regional/exhibition and Working-Dog lookups); the existing individual-profile searches are limited to at most two candidates; refine ambiguous names using verified registrations or dates of birth. Offspring are extracted only for enabled downward indexing within its generation limit. Source-specific failures are shown in the job note and revisited on a subsequent root refresh, so an unavailable public site does not discard other sources. Longer cooldowns may make a run incomplete until a later refresh. Website changes may require updating an adapter.

## Authorised HTTP source adapter

Set SOURCE_API_URL to the base URL of a service you control or have permission to access. Optional SOURCE_API_TOKEN / SOURCE_API_TOKEN_FILE supplies a Bearer token. The adapter itself must enforce the upstream licence, permitted rate, source coverage, and any restrictions. Only one remote adapter is configured in this first release; it can aggregate approved upstream sources using unique IDs. Uploaded catalogues can have arbitrary independent source names.

The application calls:

```text
GET {base}/search?name=...&dob=...&registry=...&registration=...
GET {base}/offspring?name=...&dob=...&registry=...&registration=...
```

Both return HTTP 200 and a JSON array in the same format as the import records (empty array for no result). Search returns candidates for the selected dog; offspring returns its direct offspring with a verifiable sire/dam reference (same stable source ID, registry and number, or same name and birth date). Only the first known registry is sent. Include all relevant records in a response; paging is not implemented. Results are capped at 10,000 rows and 8 MiB per request, HTTP timeout 30 seconds; each job has a four-and-a-half-minute maximum runtime. Redirects are rejected. The worker runs serially, retries failed calls and queries offspring only within the configured depth. No live source is configured by default. In Swarm, if a token is required create an external secret, mount it and set SOURCE_API_TOKEN_FILE to its path. Keep tokens out of images and Git.

### Polite online retrieval

The authorised connector deliberately takes its time: by default, after each online request completes, it waits a randomly selected **10–20 seconds** before the next request, including from dog searches to offspring lookups. A shared PostgreSQL request gate permits only one in-flight request across workers using the same Boxer Index database and retains the cooldown across restarts. A crashed request leaves a conservative reservation until the HTTP timeout plus maximum gap and a small safety margin have elapsed. Local-file-only indexing is not rate-limited.

Set `SOURCE_API_MIN_DELAY` and `SOURCE_API_MAX_DELAY` to Go duration strings (e.g. `20s` and `45s`) to match the provider's limits. Supported values satisfy 5s ≤ minimum ≤ maximum ≤ 60s; invalid settings fail startup. Never use a faster setting than the provider permits. HTTP 429, server errors (5xx) and network failures slow the entire adapter with exponential cooldowns from 1 minute to 30 minutes. Valid `Retry-After` seconds or HTTP dates are honoured when longer, including cooldowns longer than a job lease. HTTP 401/403 pause requests for at least one hour; investigate permissions rather than trying to bypass the denial. Cooldowns do not consume retry attempts for jobs that did not send a request. The application uses an identifying `User-Agent` and never rotates identities or follows redirects to evade restrictions.

The delay controls requests from Boxer Index to its configured authorised adapter, not individual upstream requests made internally by that adapter. The adapter must independently respect each provider's terms, access restrictions, robots policy where applicable, and rate limits. The opt-in direct registry adapters separately enforce the same pacing and robots rules. No browser impersonation or anti-bot circumvention is used.

## Identity rules and limitations

Dog ID is independent of source record IDs and national registrations. Exact registry + normalised registration or source + source ID is strong evidence; exact normalised name + date of birth is an additional match when sex and known identifiers do not contradict. Case, punctuation and spaces are normalised; diacritics are retained. The name of the first canonical record is preserved. Raw source observations provide provenance.

A name-only seed can resolve a unique candidate, or multiple compatible candidates that share strong identity evidence. Ambiguous matches are left for review. Name-only offspring references are **not** attached without corroboration. A parent record with no source ID, registration or birth date may remain a distinct provisional dog. Strong identities that point to multiple existing canonical dogs are recorded as conflicts rather than merging graphs destructively. The Review conflicts page supports combined dog-name search (case- and punctuation-insensitive) and conflict-type filtering across the entire unresolved queue, with pagination. Dog detail pages show a **Conflicts (count)** button only when unresolved conflicts exist for that dog; it opens the review page with the dog name already filled in. The Review conflicts page explains each issue, displays both original values and their raw evidence side by side with known source links or filenames, and lists every nonempty value reported by stored observations, linked catalogue profiles and saved conflict reports for the field (including historical reports). Choose a verified source value or keep the indexed value; other verified reports for that same field are marked reviewed. Other registry numbers and unrelated identity or pedigree conflicts remain separate. Reports that cannot be safely matched are visible but cannot be selected. For ambiguous identity searches, review each candidate independently: **Merge data into indexed dog** links compatible source evidence to the selected dog; **Merge existing dog into indexed dog** explicitly consolidates a compatible already-indexed duplicate using the same safety checks and audit history as a direct identity conflict. The selected dog ID survives, parent and value disagreements remain subject to review, and remaining candidates are not decided automatically. **Create separate dog** imports a distinct record (or keeps an already matched different dog separate). When merging is unavailable, the candidate shows the specific blocking reason even when the separate-dog action is allowed. For LOF Boxer registrations, the recognized six-digit base with an optional five-digit confirmation suffix (including legacy compact eleven-digit numbers) is considered compatible during identity checks, even if the suffix differs. The exact reported numbers remain separate aliases and source evidence; a shared base alone does not establish automatic ownership or authorize a merge, and a different base or an ambiguous compact format remains subject to review. Other registries retain their existing exact-number comparison. Known registrations and source mappings cannot be reassigned to another existing dog, and inconsistent relationships remain subject to conflict review. A decision to keep a candidate separate is remembered for its unchanged identity, preventing the same candidate from being proposed again. Unreviewed candidates stay visible until decided or dismissed. Neither action creates a new indexing root. A verified birth date or registration can be added to a selected dog to disambiguate identity. Unverified identities, cycles and invalid relationships cannot be accepted as ordinary value changes. For conflicting sire/dam reports, **Keep indexed value + add source link** retains the existing parent and stores the reporting URL or filename on the dog as disputed evidence, without asserting that it supports the accepted parent or creating any identity anchor. For a conflicting dog identity with compatible fields, **Merge data into indexed dog** fills missing data and saves the source evidence. If the source already belongs to one compatible duplicate, explicitly confirming the merge consolidates its canonical record and references into the selected dog, preserving a merge audit snapshot. Contradictory registrations, dates, sex, unsafe pedigrees, independent indexing roots and running tasks block consolidation; conflicting parent reports represented by the source remain available for review. There is no automatic unmerge. Dismissing an unsafe conflict keeps the existing data and separate records.

**Manual dog merge:** On a dog detail page select **Merge with another dog**, search for the duplicate by name or registration, and compare the two records. The selected ID survives (swap the dogs to choose the other ID). Nonconflicting values are filled automatically; explicitly choose between conflicting names, dates, sex, colours, linked parents and same-registry registration numbers. The preview lists canonical values and stored source observations for scalar fields, and source evidence for verified parent/registration options. All indexed offspring of either record are reassigned, retaining their other parent. Compatible LOF aliases and registrations from different registries are kept together. Discarded canonical alternatives are preserved in original evidence and the resolved merge audit. Source mappings, links/files, pending conflicts, indexing tasks and manual requests are transferred or deduplicated transactionally. A stale preview, unsafe pedigree, running task, absorbed indexing root, or incompatible saved identity/source decisions block the operation; if only one dog is an indexing root, retain that dog. Two independent indexing roots cannot be merged without separately reconciling their schedules. You can remove the unwanted indexing root using **Remove root** without deleting its dog data. There is no automatic unmerge.


The first populated canonical values are retained until explicitly reviewed. Verified name, colour, date of birth, sex, registration and conflicting parent reports can be reviewed individually. Choosing a source value updates the canonical field in a transaction, checking identity and pedigree constraints; keeping the existing value does not change it. Observations remain source evidence, decisions are recorded, and unchanged rejected reports do not repeatedly reopen the same review. Changed reports may require a new review. Refresh an indexing root after changing a parent to traverse the revised lineage. No probabilistic fuzzy matching or ownership/microchip collection. Do not upload human personal information; the application only needs dog identification and lineage fields.

No automatic bulk scraping of publicly searchable websites is included. Obtain appropriate authorisation before connecting a registry. A private instance does not eliminate terms or database rights. Other named external sources require a compatible export or an authorised adapter until direct support is implemented.

## Configuration

| Variable | Description |
|---|---|
| DATABASE_URL or DATABASE_URL_FILE | Required PostgreSQL DSN (a complete DSN remains supported) |
| DATABASE_PASSWORD or DATABASE_PASSWORD_FILE | Optional separate password for a PostgreSQL URL containing username and host but no password; used by Swarm |
| APP_PASSWORD or APP_PASSWORD_FILE | Required, minimum 12 characters |
| APP_USER | admin by default |
| LISTEN_ADDR | :8080 by default |
| AFBOXER_AUTHORISED | Must be true to enable the experimental AFBoxer adapter after obtaining permission; default false |
| CENTRALE_CANINE_AUTHORISED | Must be true to enable the experimental LOF Select adapter after obtaining permission; default false |
| CHIENS_DE_FRANCE_AUTHORISED | Must be true to enable the experimental adapter after obtaining permission; default false |
| PEDIGREE_ONLINE_AUTHORISED | Must be true to enable the experimental adapter after receiving written permission; default false |
| BREED_ARCHIVE_AUTHORISED | Must be true only after receiving written permission from The Breed Archive for automated Boxer-profile retrieval; default false |
| LOG_LEVEL | Application log level: TRACE, DEBUG, INFO (default), WARN or ERROR |
| REGISTRY_BROWSER_LOG_LEVEL | Isolated browser log level in Compose/Swarm; defaults to INFO |
| PUBLIC_REGISTRIES | Comma-separated opt-in direct registry IDs (see public registry sections above); default empty |
| WORKING_DOG_AUTHORISED | Must be true only after obtaining automated access permission; default false |
| CEDIA_AUTHORISED / SCC_EXPO_AUTHORISED | Must be true only after obtaining automated access permission; default false |
| CEDIA_CATALOGUES / AFBOXER_EXHIBITION_CATALOGUES / SCC_EXPO_CATALOGUES | Comma-separated selected public catalogue URLs (optional when the corresponding annual indexes are configured) |
| CEDIA_ARCHIVES / AFBOXER_EXHIBITION_ARCHIVES | Comma-separated selected annual index URLs, up to eight per source |
| AFBOXER_LITTER_CATALOGUES | Optional regional listing URLs, up to five |
| BREEDER_ARCHIVES_AUTHORISED / BREEDER_ARCHIVES | Permission flag and JSON array of selected public breeder archives |
| SOURCE_API_URL | Optional authorised adapter URL |
| SOURCE_API_TOKEN / SOURCE_API_TOKEN_FILE | Optional bearer token |
| SOURCE_API_MIN_DELAY | Minimum pause after online requests, default `10s` |
| SOURCE_API_MAX_DELAY | Maximum random pause, default `20s` |

The _FILE form takes precedence where supported. Schema creation is automatic at startup; future schema migrations will need an explicit versioning mechanism. No public sign-up, remote administration or unauthenticated API beyond a minimal health endpoint. The configured admin password is converted at startup into a randomly salted PBKDF2-HMAC-SHA256 verifier (600,000 iterations); the application retains only the verifier for authentication. Password checks are constant-time after derivation, with at most four concurrent derivations per process. Keep the existing password secret and use HTTPS at the reverse proxy; rate-limit exposed login requests there.

## Development and verification

Use Go 1.27.5 or later. CI and the container build use the latest Go 1.27 patch release. The runtime image reapplies available Alpine package updates when it is built and published.

```sh
go mod download
go vet ./...
go test -v ./...
node --check web/app.js
# Run PostgreSQL integration tests against a dedicated test database.
TEST_DATABASE_URL='postgres://user:password@localhost:5432/boxer_test?sslmode=disable' go test -v ./...
```

Integration tests create/drop an isolated temporary schema. The test verifies two overlapping sources, generation boundaries, offspring indexing, excluding unrelated dogs, repeat runs, conflict detection and preventing invalid parent links. Unit tests cover identity selection, CSV parsing, the API adapter and HTTP auth/CSRF. CI runs the tests with PostgreSQL 17 and checks that the Docker image builds. A Docker Swarm deployment has not been exercised on an actual cluster in this workspace.

## Automated vulnerability scanning

The **Vulnerability scans** workflow runs for every pull request (including its updates), on pushes to `main` and `security/**`, and each Monday at 03:17 UTC. It can also be started manually in GitHub Actions once the workflow is on the default branch.

| Scan | Scope and failure policy |
|---|---|
| govulncheck | Go standard library and dependencies; fails on reachable known vulnerabilities or scan errors. |
| Trivy filesystem | Source dependencies and supported configuration files; fails for HIGH or CRITICAL findings. |
| Trivy images | Freshly built `linux/amd64` and `linux/arm64` application images, including OS and application dependencies; fails for HIGH or CRITICAL findings, including unfixed findings. |
| CodeQL | Static security analysis of Go and browser JavaScript; fails on reported results or scan errors and uploads findings to GitHub code scanning. |

Check the workflow run's job summaries, logs and downloadable reports (retained for 30 days). CodeQL findings are also available in the repository's **Security → Code scanning** tab. Advanced CodeQL setup must not conflict with an enabled default CodeQL setup. Fork PR workflows use restricted tokens, and GitHub may require approval before running them. No registry credentials or other custom secrets are required; the security workflow never publishes images.

A scheduled run (or a manual run on the default branch) creates or updates one GitHub issue if any scan finds issues or fails to complete successfully. The issue links to the run and its reports; it is closed automatically after all checks pass. Pull request results are reported as checks, not as public issue spam. Scheduled execution and manual dispatch become available after the workflow is merged into `main`. Add these checks to your branch protection rules if you want failing scans to block merges.

## Scope of this initial release

This initial implementation focuses on targeted indexing and identity integrity. Future work: rich multi-generation pedigree views, fuzzy identity matching, genotype/health/title ingestion, COI/AVK and mating analysis, PDF imports, additional explicitly authorised provider connectors. It is not a certified pedigree registry.

### Paginated lists

The Dogs and Indexing queue pages load 50 results at a time by default. Use
First/Previous/Next/Last, the page number, or the 25/50/100/200 results-per-page
selector to navigate all records. Dog searches count only matching dogs and
restart on the first page. Queue refresh retains the selected page, clamping
to the last available page if the current run changes.

On the **Indexing queue** page, use **Pause** or **Cancel** for a queued
task, or **Resume** / **Cancel** for a paused task. Paused jobs keep their
retry attempts and cooldown and will not be claimed by the worker, even
after a restart. Automatic refresh waits while a run has paused tasks.
Cancellation is permanent for that task in the current run (including
if another pedigree path discovers it again); it never removes indexed
dogs or stops other jobs. Running jobs are not interrupted. The next
scheduled refresh can index cancelled tasks again, and explicitly using
**Index now** or changing root configuration replaces the current run,
including paused and cancelled tasks. To stop ongoing scheduled indexing
for a dog, disable its indexing root instead.

Use **Pause all**, **Resume all** or **Cancel all** to apply the respective
action to all eligible tasks in all current indexing runs, across every
page. Cancel all includes paused tasks and requires confirmation.
Running, completed and failed tasks are unaffected. This is a one-time
action on the queue, not a global worker pause: running jobs may discover
new tasks and future runs may enqueue additional work. The UI reports
the number of tasks changed.

The authenticated JSON endpoint `POST /api/jobs/{id}/action` accepts
`{"action":"pause"}`, `{"action":"resume"}`, or `{"action":"cancel"}`.
It returns the job ID and new state. Invalid transitions return HTTP 409,
and jobs no longer in the current run return HTTP 404. The existing
application request headers are required. The bulk endpoint
`POST /api/jobs/action` accepts the same actions, affects all eligible
current-run tasks in one transaction, and returns `affected` (the number
of jobs changed) and `state`. Zero eligible jobs is a successful no-op.

API clients can request `GET /api/dogs?q=...&page=1&page_size=50` or
`GET /api/jobs?page=1&page_size=50`. Both return an object containing
`items`, `page`, `page_size`, `total`, and `total_pages`. Pages are
one-based, with an empty result represented by page 1 of 1. Page sizes must
be 1–200. Requests without either pagination parameter retain the legacy
array response and its original limit (200 dogs or 300 jobs).

### Pedigree visualization

Open **Pedigree** in the navigation and search for an indexed dog, or use
**Visualize pedigree** from a dog's details (or **Pedigree** in the dog list).
Choose ancestor and offspring generation limits independently (0–100;
default 3 ancestors and 2 offspring generations). Zero hides that direction.
The graph queries the existing indexed data only; it does not initiate
additional source requests. Every canonical dog is displayed once, with all
known sire and dam links between displayed dogs. Same-name dogs with distinct
canonical IDs remain separate. The displayed generation distance is the
shortest path from the selected dog; shared ancestors may be positioned
higher to keep all parent-to-child arrows flowing downwards. Sire links are
blue and dam links are rust-coloured; adjacent-generation connections are
solid, and connections spanning multiple displayed rows are dashed.

Scroll or drag to pan, zoom in/out, fit the graph, or center the selected dog.
Use the full-screen button at the bottom right to fill the browser window
while keeping the graph controls and current zoom. Click it again or press
Escape to restore the normal view. Full-screen mode is retained when
re-centering on another dog or changing generation settings. Leaving the
visualization (including returning to the dog picker) restores the normal
layout.
Hover or focus a card to highlight all displayed dogs and edges on every
directed lineage between the hovered dog
and the selected dog, including longer alternatives to direct or shorter
paths. Every highlighted dog lies on an unbroken ancestor-to-descendant
chain between those endpoints. Paths never change direction; collateral
branches and routes bypassing either endpoint are excluded. Hovering the
selected dog itself highlights only that dog. The same behavior applies in
full-screen mode and after re-centering or updating the graph.
Click the dog name for details or its center icon to make it the selected
dog. The URL retains
generation settings. A graph with more than 1,500 dogs is rejected with a
message to reduce the generation limits (no silent truncation).

The authenticated endpoint
`GET /api/dogs/{id}/pedigree?up=3&down=2` returns the root ID, requested depths,
unique nodes with shortest generation distances, and parent-child edges
identified by canonical dog IDs and sire/dam roles.
