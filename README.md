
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

## What it is

`ct-hulhu` reads Certificate Transparency (CT) logs directly. Most subdomain tools ask a third-party service such as crt.sh for CT data. `ct-hulhu` skips that service. It fetches entries from the logs, parses each certificate, and prints the names that match your filter.

It works as a one-shot scrape or as a monitor that keeps running and prints new matches. Both can resume from saved state.

Sample output (illustrative):

```bash
$ ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -d example.com -from-end -n 1000 -silent
api.example.com
staging.example.com
sub.example.com
```

## Install

Download a prebuilt binary from the [GitHub Releases](https://github.com/TheArqsz/ct-hulhu/releases) page.

With Go 1.27.4 or newer (the version in `go.mod`):

```bash
go install -v github.com/TheArqsz/ct-hulhu/cmd/ct-hulhu@latest
```

To build from source:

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
# Last 10,000 entries of one log, filtered to example.com
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -d example.com -from-end -n 10000

# First 50,000 entries, all names, JSON output
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -n 50000 -json
```

A scrape reads entries in this way:

- With neither `-n` nor `-from-end`, it reads the whole log from index 0.
- With `-from-end` and no `-n`, it reads the last 10,000 entries.
- With `-n`, it reads that many entries. Use `-from-end` to take them from the newest end.
- `-start` sets the first index. With `-from-end` and `-n`, `-start` is ignored.

For a tiled (static-ct-api) log, pass the monitoring URL shown by `-ls`, not the submission URL. Each `-lu` URL is probed for both log types.

Without `-lu`, `ct-hulhu` reads Google's log list and scrapes every log that matches `-log-state`:

```bash
ct-hulhu -d example.com -from-end -n 1000
```

### Monitor

Monitor mode polls each log for new entries and prints matches as they appear:

```bash
# Watch one log for example.com
ct-hulhu -m -d example.com -lu https://ct.cloudflare.com/logs/nimbus2027/

# Poll every 5 seconds, silent for piping
ct-hulhu -m -d example.com -pi 5 -silent

# Send new matches to another tool
ct-hulhu -m -d example.com -silent | httpx -silent | nuclei -t cves/
```

Monitor mode works like this:

- By default it starts at the current tree size, so old entries are not read.
- Each log is polled every `-pi` seconds. Logs are polled independently.
- It fetches only the new entries. A backlog is read in steps of up to 100,000 entries, and the position is saved after each step.
- Each log can use up to `-w` workers.
- Entries that failed are kept as gaps and retried on later polls.

Every monitor run saves its position per log in `-state-dir`. To continue from that position, add `-resume`:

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

Results go to stdout. Logs and progress go to stderr. Use `-silent` when piping:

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

Plain text is the default. It prints one value per line, in the order it is found.

```
sub.example.com
api.example.com
staging.example.com
```

With `-d`, only matching names are printed. JSON output always lists every name on the certificate.

JSON lines (`-json`) print the certificate metadata on each line. `-f` is ignored.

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
  -nd, -no-dedup              print duplicate values too (no deduplication)

UPDATE:
  -up, -update                update ct-hulhu to latest version
  -duc, -disable-update-check disable automatic update check

STATE:
       -resume                resume a scrape or monitor from its last saved position
       -state-dir string      state file directory, use a separate one for each monitor (default: ~/.ct-hulhu)
```

## How it works

### Log APIs

CT logs expose their entries through one of two read APIs. ct-hulhu supports both, and parses the entries the same way.

- **RFC 6962** is the original API. It is served by a running server. The client calls `get-sth` for the tree size and `get-entries?start=N&end=M` for entries. See [RFC 6962](https://datatracker.ietf.org/doc/html/rfc6962).
- **static-ct-api** publishes the same data as static files. The client reads `checkpoint` for the tree size and `tile/data/<N>` for entries. Each tile holds 256 entries. The last tile may be partial. It is requested as `tile/data/<N>.p/<W>`, where `W` is its entry count. If that request returns 404, the full tile is requested. See [static-ct-api](https://c2sp.org/static-ct-api).

[Chrome's log policy](https://googlechrome.github.io/CertificateTransparency/log_policy.html) requires logs applying for inclusion to conform to static-ct-api. It allows RFC 6962 only for logs that applied before January 1, 2027.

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

An empty response counts as a failure. Four batches in a row dropped for transient errors, with no success in between, stop requests for the rest of the range.

### Concurrent logs

- A scrape runs up to four logs at once.
- Logs on the same host and port run one at a time, so `-rl` applies to that host.
- Each log uses its own `-w` workers. Total connections can reach four times `-w` when the logs are on different hosts.
- Each log saves its own resume state.
- Entries from different logs can interleave in the output. Lines are not split.

### Adaptive workers

- The pool starts with one worker.
- Every 500 ms it compares the requests since the last check.
- It adds a worker, up to `-w`, when fewer than 10% of requests failed.
- It removes a worker, keeping at least one, when 25% or more failed.

### Deduplication

Output is deduplicated by default. The keys depend on the output mode:

| Mode | Key |
| --- | --- |
| Plain text | Each domain, IP and email value, so each prints once |
| `-f certs` and `-json` | Log URL and entry index |

The seen set holds up to 1,000,000 keys. After that, new keys are no longer recorded, so their repeats can print again, and a warning is printed once. Use `-nd` to turn deduplication off. With `-nd`, no keys are stored. Plain text still prints a value once per certificate. JSON keeps the certificate's values as they are.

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

Filtering happens on your machine. The logs receive requests for tree sizes and entries, not your filter.

## Limitations

- Signed tree heads, signatures and Merkle proofs are not verified, for either API. The output does not prove that a certificate was logged.
- Deduplication stops tracking new values after 1,000,000 keys. Use `-nd` if you need every match.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for build instructions, project structure and the development workflow.

## License

[MIT](LICENSE.md)
