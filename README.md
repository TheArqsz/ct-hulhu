
<div align="center">
<img src="assets/ct-hulhu.png" alt="ct-hulhu logo" width="20%"/>
<h1>ct-hulhu</h1>

<p>Simple Certificate Transparency log parser built for recon.</p>
<p>
<a href="https://github.com/TheArqsz/ct-hulhu/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/TheArqsz/ct-hulhu/ci.yml?branch=main&label=CI&style=for-the-badge" alt="CI status"></a>
<a href="https://scorecard.dev/viewer/?uri=github.com/TheArqsz/ct-hulhu"><img src="https://img.shields.io/ossf-scorecard/github.com/TheArqsz/ct-hulhu?label=openssf+scorecard&style=for-the-badge" alt="OpenSSF Scorecard"></a>
<a href="https://github.com/TheArqsz/ct-hulhu/releases/latest"><img src="https://img.shields.io/github/v/release/TheArqsz/ct-hulhu?style=for-the-badge" alt="Latest release"></a>
<a href="LICENSE.md"><img src="https://img.shields.io/github/license/TheArqsz/ct-hulhu?style=for-the-badge" alt="License"></a>
</p>
</div>

## Why?

Most subdomain enumeration tools get CT data from a third-party service such as crt.sh. That works until:

- the service is down or rate-limits you
- you don't want to tell a third party who your target is
- the service doesn't index the log you need
- you need new certificates as they appear, not cached results

`ct-hulhu` reads the CT logs itself. Run it once over a range of entries, or leave it monitoring. Either way you can stop it and resume later.

For example:

```bash
$ ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -d example.com -from-end -n 1000 -silent
api.example.com
staging.example.com
sub.example.com
```

## Install

Download a prebuilt binary from the [GitHub Releases](https://github.com/TheArqsz/ct-hulhu/releases) page.

Or install with Go 1.27.4 or newer:

```bash
go install -v github.com/TheArqsz/ct-hulhu/cmd/ct-hulhu@latest
```

Or build from source:

```bash
git clone https://github.com/TheArqsz/ct-hulhu.git
cd ct-hulhu
make build
```

### Verify a release

<details>
<summary>Check a downloaded archive</summary>

Download an archive, `checksums.txt` and `checksums.txt.sigstore.json` from the release page. Then run:

```bash
cosign verify-blob --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/TheArqsz/ct-hulhu/.github/workflows/release.yml@refs/heads/main --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

On macOS, use `shasum -a 256 --ignore-missing -c checksums.txt` instead.

Releases from v1.1.1 on are signed. Releases from v1.1.11 on also have a GitHub build attestation. You can check an archive with the [GitHub CLI](https://cli.github.com/):

```bash
gh attestation verify ct-hulhu_<version>_linux_amd64.tar.gz -R TheArqsz/ct-hulhu
```

</details>

## Usage

### List logs

```bash
ct-hulhu -ls
ct-hulhu -ls -log-state all
ct-hulhu -ls -json
```

`-log-state` picks logs by their state in Google's log list. It applies to `-ls` and to a run without `-lu`. A log given with `-lu` is used whatever its state.

| State | Meaning | New entries |
| --- | --- | --- |
| `usable` (default) | Recognised by Chrome and safe for certificate authorities to log to. | Yes |
| `qualified` | Accepted into Chrome, but not yet known to all Chrome versions. | Yes |
| `readonly` | Closed to new certificates. Old entries can still be scraped. | No |
| `retired` | No longer relied on for new certificates. It may be unreliable or offline. | Do not count on it |
| `all` | Every log in the list, including pending and rejected ones. | Depends on the log |

See Chrome's [log lifecycle](https://googlechrome.github.io/CertificateTransparency/log_states.html) for the full definitions.

### Scrape a log

```bash
# Last 10 000 entries of one log, filtered to example.com
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -d example.com -from-end -n 10000

# First 50 000 entries, all names, JSON output
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -n 50000 -json
```

By default a scrape reads the **whole log**, which can be billions of entries. Narrow it with:

- `-n 5000`: read 5 000 entries, from the beginning of the log
- `-from-end`: read the newest entries (10 000 unless you set `-n`)
- `-start 1000000`: begin at that index (ignored when both `-from-end` and `-n` are set)

For a tiled (static-ct-api) log, pass the monitoring URL shown by `-ls`, not the submission URL. Each `-lu` URL is probed for both log types. A URL that names a log already given, with or without the trailing slash or `http://`, is skipped with a warning, so each log is scraped once.

Without `-lu`, `ct-hulhu` reads Google's log list and scrapes every log that matches `-log-state`:

```bash
ct-hulhu -d example.com -from-end -n 1000
```

### Monitor

Use `-m` to keep watching and print matches as new certificates are logged:

```bash
# Watch one log for example.com
ct-hulhu -m -d example.com -lu https://ct.cloudflare.com/logs/nimbus2027/

# Poll every 5 seconds, silent for piping
ct-hulhu -m -d example.com -pi 5 -silent

# Send new matches to another tool
ct-hulhu -m -d example.com -silent | httpx -silent | nuclei -t cves/
```

A monitor starts at the current end of each log, so it does not read old entries. Every `-pi` seconds it fetches what is new. Logs are polled independently, so a slow one does not hold up the rest. Entries it cannot fetch are retried on later polls. A large backlog is read 100 000 entries at a time, saving the position after each step.

The position in each log is saved in `-state-dir`. Add `-resume` to carry on from it:

```bash
ct-hulhu -m -d example.com -resume -o domains.txt
```

- A log without saved state starts at the current tree size.
- With `-resume`, a log with saved state is still followed after it leaves the `-log-state` selection. A log removed from the log list is not followed.
- Without `-resume`, the saved position is replaced. A warning shows how many entries are skipped.
- After a restart, results can repeat.
- Two monitors need separate `-state-dir` values.
- With `-resume`, `-o` is appended to. Without it, `-o` is overwritten.
- Piped output counts as done once it is handed to the pipe, even if the next program has not processed it.
- Changing the domains does not search old entries again. The saved state holds only each log's position and gaps.

### Resume a scrape

```bash
ct-hulhu -lu <log-url> -d example.com -resume
```

State is saved in `~/.ct-hulhu/`, one file per log URL. With `-resume`, the `-o` file is appended to instead of overwritten. Monitor state is described above.

### Pipelines

Results go to stdout and everything else to stderr. Add `-silent` when piping:

```bash
# Subdomain enumeration, HTTP probe, vulnerability scan
ct-hulhu -d example.com -from-end -n 100000 -silent | httpx -silent | nuclei -t cves/

# Domains from stdin
echo "example.com" | ct-hulhu -d - -silent

# Domains from a file, saved to a file
ct-hulhu -df targets.txt -from-end -n 50000 -silent -o domains.txt

# Full certificate data as JSON
ct-hulhu -lu <log-url> -d example.com -json -n 10000
```

### Exit status

| Mode | Exits 1 when |
| --- | --- |
| Scrape | No log could be scraped, the log list could not be fetched, the output could not be written, or the scrape was interrupted. With `-lu`, an entry range could not be fetched, or a given log could not be reached. |
| Monitor | The log list could not be fetched, no log could be followed, the output could not be written, or saved state could not be written with `-resume`. |

Interrupting a monitor with Ctrl+C exits 0. A second Ctrl+C forces the program to exit.

## Output formats

The default is plain text, one value per line:

```
sub.example.com
api.example.com
staging.example.com
```

With `-d`, only matching names are printed. JSON output always lists every name on the certificate.

With `-json`, each line is one certificate with its metadata, and `-f` is ignored:

```json
{"domains":["*.example.com","sub.example.com"],"cn":"sub.example.com","issuer":"Let's Encrypt","not_before":"2025-01-01T00:00:00Z","not_after":"2025-04-01T00:00:00Z","serial":"abc123","is_precert":true,"log_url":"https://ct.cloudflare.com/logs/nimbus2027/","index":12345}
```

Use `-f` to choose what plain text prints:

| Value | Prints |
| --- | --- |
| `domains` | DNS names, plus the CN when it is a hostname. This is the default. |
| `ips` | IP addresses from the SANs. |
| `emails` | Email addresses from the SANs. |
| `certs` | One summary line per certificate. |
| `all` | Domains, then IPs, then emails. |

## Flags

```
TARGET:
  -d,  -domain string[]        target domain(s) or IP(s) to filter (comma-separated, - reads stdin)
  -df string                   file containing target domains (one per line)

LOG SELECTION:
  -lu, -log-url string[]      CT log URL(s) to scrape
  -ls, -list-logs             list available CT logs and exit
       -log-state string      filter logs by state: usable/readonly/retired/qualified/all (default: usable)

SCRAPING:
  -w,  -workers int           concurrent fetch workers, per log (default: 4)
  -pw, -parse-workers int     concurrent parse workers, 0 = auto (default: 0)
  -bs, -batch-size int        entries per request (default: 256)
  -rl, -rate-limit int        max requests/sec per log, 0 = unlimited (default: 0)
  -to, -timeout int           HTTP timeout in seconds (default: 30)
       -retries int           retries per failed request (default: 3)
       -start int             start entry index (default: auto)
  -n,  -count int             entries to fetch, 0 = all (default: 0)
       -from-end              start from newest entries

MONITOR:
  -m,  -monitor               continuous monitoring mode
  -pi, -poll-interval int     seconds between polls (default: 10)

OUTPUT:
  -o,  -output string         output file path
  -j,  -json                  JSON line output (all fields, -f is ignored)
  -f,  -fields string         output fields: domains/ips/emails/certs/all (default: domains)
  -s,  -silent                only output results (no banner, no progress)
  -v,  -verbose               verbose/debug output
  -nc, -no-color              disable color output (automatic with NO_COLOR or when stderr is not a terminal)
  -nd, -no-dedup              print repeated values too (plain-text modes only)

UPDATE:
  -up, -update                update ct-hulhu to latest version
  -duc, -disable-update-check disable automatic update check

STATE:
       -resume                resume a scrape or monitor from its last saved position
       -state-dir string      state file directory, use a separate one for each monitor (default: ~/.ct-hulhu)
```

## How it works

### Log APIs

CT logs have two different read APIs. ct-hulhu speaks both and parses the entries the same way.

- [**RFC 6962**](https://datatracker.ietf.org/doc/html/rfc6962) is the original API, answered by a live server: `get-sth` returns the tree size and `get-entries?start=N&end=M` returns entries.
- [**static-ct-api**](https://c2sp.org/static-ct-api) serves static files: `checkpoint` holds the tree size and `tile/data/<N>` holds 256 entries. An unfinished tile is at `tile/data/<N>.p/<W>`, where `W` is its entry count. If that returns 404, ct-hulhu fetches the full tile.

[Chrome's log policy](https://googlechrome.github.io/CertificateTransparency/log_policy.html) requires logs applying for inclusion to conform to static-ct-api. It allows RFC 6962 only for logs that applied before 1 January 2027.

### Scrape pipeline

```mermaid
flowchart LR
    A["Tree size<br/>get-sth or checkpoint"] --> B["Batches<br/>-bs entries, or one tile"]
    B --> C["Workers fetch<br/>adaptive pool"]
    C --> D{"Raw byte check<br/>1 to 64 -d targets"}
    D -- "no match" --> X["Skip entry"]
    D -- "match, or not checked" --> E["Parse X.509<br/>CN, SANs, issuer, serial"]
    E -- "no -d filter" --> G["Dedup and write<br/>stdout or -o file"]
    E -- "-d set" --> F{"Names and IPs match -d"}
    F -- "no match" --> X
    F -- "match" --> G
```

- Batches hold `-bs` entries, or one tile for tiled logs.
- X.509 certificates come from `leaf_input`, and precertificates from `extra_data`.
- The byte check is case-insensitive, also scans an IP target's binary form, and is skipped above 64 targets.

### Failed requests

```mermaid
flowchart TD
    A["Request fails"] --> B{"4xx other than 429?"}
    B -- "yes" --> C["Drop batch at once"]
    B -- "no" --> D["Retry the request up to -retries times<br/>wait 1s, 2s, 4s, ... (max 30s)<br/>or Retry-After if longer (429, 503; max 60s)"]
    D -- "still failing" --> F{"Batch tried 4 times?"}
    F -- "no" --> G["Request the batch again"]
    F -- "yes" --> H["Drop batch"]
    H --> I{"4 batches in a row dropped?"}
    I -- "yes" --> J["Stop requesting the rest of the range"]
    I -- "no" --> K["Continue with next batch"]
```

An empty response counts as a failure. Only transient errors count towards the four dropped batches, and any success resets the count.

### Concurrent logs

- A scrape runs up to four logs at once.
- Logs on the same host and port run one at a time, so `-rl` applies to that host.
- Each log uses its own `-w` workers. Across different hosts that is up to four times `-w` connections.
- Each log saves its own resume state.
- Output from different logs is mixed, one whole line at a time.

### Adaptive workers

Each log starts with one worker. Every 500 ms the pool adds one (up to `-w`) if fewer than 10% of requests failed, or removes one if 25% or more did.

### Deduplication

Plain-text output (`-f domains`, `ips`, `emails`, `all`) prints each domain, IP and email value once. ct-hulhu remembers up to 10 000 000 values, about 45 bytes each. Past that it prints a warning, and newer values can repeat.

`-json` and `-f certs` print each entry once and keep no record of entries, so they use no memory for deduplication. Each log entry reaches the output once per run.

`-nd` turns value deduplication off for plain-text output: a value that repeats across certificates prints again. It has no effect on `-json` or `-f certs`. Within one certificate, a value still prints only once.

### Domain filters

- `-d example.com` matches `example.com`, any subdomain of it, and wildcard names such as `*.example.com`.
- A leading `.` or a leading `*.` is removed, so `-d .example.com` and `-d '*.example.com'` match the same names as `-d example.com`.
- IP filters match IP SANs. When an IP filter matches, plain text (`-f domains`) prints all of the certificate's names, not only the matching ones.
- Internationalised names are converted to punycode before matching.

## Network connections

ct-hulhu connects to:

- The CT logs you scrape or monitor.
- `www.gstatic.com`, for [Google's CT log list](https://www.gstatic.com/ct/log_list/v3/log_list.json). It is read when `-ls` is used, or when no `-lu` is given.
- GitHub, for the update check. The check runs at startup unless `-duc` or `-silent` is set. `-up` also connects to GitHub.

Filtering happens on your machine, so your target list is never sent anywhere.

## Limitations

- No verification of tree heads, signatures or Merkle proofs. Treat the output as what the log served, not as proof that a certificate was logged.
- Plain-text deduplication covers the first 10 000 000 values only.
- With `-resume`, an entry that an earlier run wrote but did not save progress for is written again.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for build instructions, project structure and the development workflow.

## License

[MIT](LICENSE.md)
