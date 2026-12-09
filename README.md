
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

Most subdomain enumeration tools query third-party services (crt.sh, certspotter API, etc.) for CT data. This works until:

- The service is down or rate-limited
- You don't want to reveal your target to third parties
- The service doesn't index the log you need
- You need real-time monitoring, not cached results

`ct-hulhu` talks directly to CT logs. You get raw, unfiltered access to certificate data the moment it's logged.

## Install

```bash
go install -v github.com/TheArqsz/ct-hulhu/cmd/ct-hulhu@latest
```

Or build from source:

```bash
git clone https://github.com/TheArqsz/ct-hulhu.git
cd ct-hulhu
make build
```

The binary is a single static file.

### Verify a release

Download an archive, `checksums.txt` and `checksums.txt.sigstore.json` from the release page, then run:

```bash
cosign verify-blob --bundle checksums.txt.sigstore.json --certificate-identity https://github.com/TheArqsz/ct-hulhu/.github/workflows/release.yml@refs/heads/main --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

On macOS, use `shasum -a 256 --ignore-missing -c checksums.txt` instead. Releases from v1.1.1 on are signed; older releases have no signature file.

Releases after v1.1.10 also have a GitHub build attestation. As an alternative to the steps above, you can check a downloaded archive with the [GitHub CLI](https://cli.github.com/), for example:

```bash
gh attestation verify ct-hulhu_<version>_linux_amd64.tar.gz -R TheArqsz/ct-hulhu
```

## Usage

### List available CT logs

```bash
ct-hulhu -ls
ct-hulhu -ls -log-state all    # include retired/readonly logs
ct-hulhu -ls -json              # JSON output for scripting
```

### Scrape a specific log

```bash
# Last 10k entries from a log, filter for your target
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -d example.com -from-end -n 10000

# First 50k entries, all domains, JSON output
ct-hulhu -lu https://ct.cloudflare.com/logs/nimbus2027/ -n 50000 -json
```

For a tiled (static-ct-api) log, `-lu` takes the monitoring URL shown by `-ls`, not the submission URL. Each `-lu` URL is checked for both log types.

### Auto-discover logs

When you don't specify `-lu`, `ct-hulhu` fetches [Google's CT log list](https://www.gstatic.com/ct/log_list/v3/log_list.json) and scrapes all usable RFC 6962 and tiled (static-ct-api) logs.

```bash
ct-hulhu -d example.com -from-end -n 1000
```

### Monitor mode

Watch CT logs for new certificates in real-time:

```bash
# Monitor a log, output new domains matching example.com
ct-hulhu -m -d example.com -lu https://ct.cloudflare.com/logs/nimbus2027/

# Poll every 5 seconds, silent mode for piping
ct-hulhu -m -d example.com -pi 5 -silent

# Feed new domains directly into your pipeline
ct-hulhu -m -d example.com -silent | httpx -silent | nuclei -t cves/
```

By default monitor starts at the current tree position (no history replay). It polls `get-sth` (RFC 6962) or `checkpoint` (tiled) for tree size changes. When new entries appear, only the delta is fetched and processed. Entries it could not fetch are saved and retried, at most 100,000 per log per poll interval. Each log is polled on its own schedule and gets up to `-w` workers, so a slow log does not hold up the others.

Every `-m` run saves its position for each log in `-state-dir`. With `-resume` it carries on from there and catches up on everything logged since:

```bash
ct-hulhu -m -d example.com -resume -o domains.txt
```

- A log with no saved position starts at the current tree position.
- With `-resume`, logs with saved state are still followed after they leave the `-log-state` selection. A log removed from the log list is not followed.
- Without `-resume` the saved position is replaced, with a warning if entries are skipped.
- Results can repeat after a restart.
- Two monitors need separate `-state-dir` values.
- Piped output counts as done once it is handed to the pipe, even if the next program has not processed it.
- Changing the domains does not search old entries again.
- The `-o` file is appended to with `-resume` and overwritten without it.

### Pipeline integration

ct-hulhu follows simple rule: data goes to stdout, everything else goes to stderr. Use `-silent` for clean piping. The exit status is non-zero if no log could be scraped or the output could not be written. A scrape (not `-m`) also exits non-zero if it was interrupted or, for logs given with `-lu`, if any of them could not be fetched completely.

```bash
# Subdomain enum -> HTTP probe -> vuln scan
ct-hulhu -d example.com -from-end -n 100000 -silent | sort -u | httpx -silent | nuclei -t cves/

# Domains from stdin
echo "example.com" | ct-hulhu -d - -silent

# Domain list from file
ct-hulhu -df targets.txt -from-end -n 50000 -silent -o domains.txt

# JSON output with full cert metadata
ct-hulhu -lu <log-url> -d example.com -json -n 10000
```

### Resume interrupted scrapes

```bash
ct-hulhu -lu <log-url> -d example.com -resume
# Ctrl+C anytime, run the same command again to continue
```

State is saved to `~/.ct-hulhu/` per log URL. With `-resume`, the `-o` file is appended to instead of overwritten. For monitor mode, see [Monitor mode](#monitor-mode).

## Flags

```
TARGET:
  -d,  -domain string[]        target domain(s) or IP(s) to filter (comma-separated, - reads stdin)
  -df                          file containing target domains (one per line)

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

UPDATE:
  -up, -update                update ct-hulhu to latest version
  -duc, -disable-update-check disable automatic update check

STATE:
       -resume                resume a scrape or monitor from its last saved position
       -state-dir string      state file directory, use a separate one for each monitor (default: ~/.ct-hulhu)
```

## How it works

### Two log APIs

CT logs publish their data through one of two read APIs. [RFC 6962](https://datatracker.ietf.org/doc/html/rfc6962), the original from 2013, answers requests such as `get-entries` from a running server. [static-ct-api](https://c2sp.org/static-ct-api) publishes the same data as static files, which are cheaper to serve and easy to cache. Certificates are submitted the same way to both, but the read APIs are incompatible, so a client has to implement each one.

New logs are moving to static-ct-api. Under Chrome's [log policy](https://googlechrome.github.io/CertificateTransparency/log_policy.html), a new log can apply as RFC 6962 only until January 1, 2027, and Let's Encrypt has [shut down its RFC 6962 logs](https://letsencrypt.org/2025/08/14/rfc-6962-logs-eol), saying the original design did not scale well enough. `ct-hulhu` reads both. It does not verify signatures or Merkle proofs for either.

### CT log protocol ([RFC 6962](https://datatracker.ietf.org/doc/html/rfc6962))

CT logs are append-only Merkle trees of TLS certificates. Browsers require publicly trusted TLS certificates to be logged ([Chrome CT policy](https://googlechrome.github.io/CertificateTransparency/ct_policy.html)). The protocol exposes two endpoints we care about:

- **`get-sth`** - Returns the [Signed Tree Head](https://datatracker.ietf.org/doc/html/rfc6962#section-4.3) (current tree size + root hash). This is how we know how many entries exist and detect new ones.
- **`get-entries?start=N&end=M`** - Returns raw log entries ([MerkleTreeLeaf](https://datatracker.ietf.org/doc/html/rfc6962#section-3.4) structures and their certificate chains).

### Tiled logs ([static-ct-api](https://c2sp.org/static-ct-api))

Tiled logs are fetched with plain GET requests:

- **`checkpoint`** - Text file with the origin, the tree size on line 2 and the root hash on line 3.
- **`tile/data/<N>`** - Entries `N*256` to `N*256+255`, concatenated. The last tile of a tree is partial when the size is not a multiple of 256. It is served as `tile/data/<N>.p/<W>`, where `W` is the number of entries in it. If a partial tile is not available, the full tile is fetched instead.

Each entry is converted to the same MerkleTreeLeaf layout that RFC 6962 logs return, so the certificate parser is shared. The `-bs` flag does not apply to tiled logs, which are read one 256-entry tile per request.

### Scraping pipeline

1. Query `get-sth` (RFC 6962) or `checkpoint` (tiled) to get the tree size
2. Generate batch ranges based on `-start`, `-n`, `-from-end`
3. Adaptive worker pool fetches batches concurrently (starts with 1 worker and scales on the error rate)
4. RFC 6962 entries are returned as base64 `leaf_input` and `extra_data`. Tiled entries are read from data tiles and converted to the same layout. Each entry is parsed as a MerkleTreeLeaf. X.509 certificates are read from `leaf_input`, precertificates from `extra_data`
5. **Fast-path filtering**: if `-d` is set, raw DER bytes are scanned for the target domain string (for an IP address, also its binary form) *before* full X.509 parsing. Domain names appear as ASCII in DER-encoded certs (per [RFC 5280 encoding rules](https://datatracker.ietf.org/doc/html/rfc5280#section-4.2.1.6)), so this is a cheap pre-filter that avoids expensive ASN.1 parsing on non-matching entries.
6. Full [X.509](https://datatracker.ietf.org/doc/html/rfc5280) parse extracts Subject CN, DNS SANs, IP SANs, email SANs, issuer, serial, validity
7. Domain matching supports exact, subdomain (`.example.com` matches `sub.example.com`) and wildcard certs (`*.example.com`). IP filters match IP SANs, and internationalised names are converted to punycode before matching
8. Output is deduplicated (by value in plain text, by log entry in JSON) and streamed to stdout/file

### Concurrent logs

A scrape runs up to 4 logs at once. Logs on the same host (same hostname and port) run one at a time, so requests to one server are never multiplied and `-rl` keeps its meaning. Each log uses its own `-w` workers, so the number of connections is up to 4 times `-w` when logs sit on different hosts. Each log writes its own resume state, and entries from different logs can interleave in the output. Lines are whole, and the set of results is the same as scraping the logs one by one.

### Adaptive concurrency

The worker pool starts with 1 goroutine. Every `500ms` it adds one, up to `-w`, if fewer than `10%` of the requests since the last check failed, and removes one, keeping at least one, if `25%` or more did. This avoids hammering logs that are slow to respond while maximizing throughput on fast ones. Failed requests are retried with exponential backoff, waiting longer when a 429 or 503 response asks for it (at most 60 seconds). 4xx responses other than 429 are not retried. A batch that still fails, or comes back empty, is requested up to three more times. After four batches in a row are dropped with no success in between, the rest of that range is dropped without further requests, so a dead log no longer keeps a scrape busy. A scrape reports whatever is still missing as dropped, and with `-resume` the saved position stays before the gap. In monitor mode the dropped range is kept as a gap and retried on the next poll.

### Monitor mode

Polls `get-sth` (RFC 6962) or `checkpoint` (tiled) at a configurable interval. When the tree size grows, fetches the new entries (the delta between old and new tree size). A large backlog is fetched in steps of up to 100,000 entries, and the position is saved after each step. Entries that failed earlier are retried, at most one step per poll interval; a range that gave up (see Adaptive concurrency) is retried the same way. Deduplication persists across the entire monitoring session, but not across restarts.

## Output formats

**Plain text** (default) - one domain per line, deduplicated:
```
sub.example.com
api.example.com
staging.example.com
```
With `-d`, only matching names are printed. JSON output always lists every name.

**JSON lines** (`-json`) - full certificate metadata per line, `-f` is ignored:
```json
{"domains":["*.example.com","sub.example.com"],"cn":"sub.example.com","issuer":"Let's Encrypt","not_before":"2025-01-01T00:00:00Z","not_after":"2025-04-01T00:00:00Z","serial":"abc123","is_precert":true,"log_url":"https://ct.cloudflare.com/logs/nimbus2027/","index":12345}
```

**Other field modes** (`-f`):
- `domains` - DNS SANs, plus the CN if it is a hostname (default)
- `ips` - IP addresses from SANs
- `emails` - email addresses from SANs
- `certs` - one-line cert summaries
- `all` - domains + IPs + emails combined

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for build instructions, project structure, conventions and development workflow.

## References

- [RFC 6962](https://datatracker.ietf.org/doc/html/rfc6962) - Certificate Transparency v1 (protocol implemented by ct-hulhu)
- [static-ct-api](https://c2sp.org/static-ct-api) - Static (tiled) Certificate Transparency read API
- [RFC 5280](https://datatracker.ietf.org/doc/html/rfc5280) - X.509 PKI certificate format
- [Chrome CT Policy](https://googlechrome.github.io/CertificateTransparency/ct_policy.html) - Browser-enforced logging requirements
- [Google CT Log List](https://www.gstatic.com/ct/log_list/v3/log_list.json) - Public log discovery endpoint (v3 schema)

## License

[MIT](LICENSE.md)
