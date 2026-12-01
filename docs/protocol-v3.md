# Handshake protocol v3

Exact formats for an auditor. Code: `internal/proto/v3.go` (messages, key schedule), `internal/auth/auth.go` (`Mac3`, hello keys),
`internal/auth/users.go` (user keys, unchanged). Vectors: `internal/proto/testdata/v3-*.golden` (regenerate with
`go test ./internal/proto -run Golden -update`). v2 (0.9.x) is unchanged and described in [security.md](security.md).

All integers are big endian. `||` is concatenation. `H` is SHA-256, `HMAC` is HMAC-SHA256, `HKDF` is RFC 5869 with SHA-256
(`crypto/hkdf`), X25519 is `crypto/ecdh` (a zero shared secret is an error). AEAD is AES-256-GCM (`crypto/cipher`).

## Primitives and labels

`Mac3(key, label, parts...) = HMAC(key, u8(len(label)) || label || parts...)`. The length prefix makes the labels prefix-free.

| label | used for |
|---|---|
| `hstun3 hello mac` | `Mac3` key = PSK: the hello's MAC |
| `hstun3 challenge` | `Mac3` key = PSK: the challenge's MAC |
| `hstun3 proof` | `Mac3` key = kc_c: the client's proof |
| `hstun3 accept` | `Mac3` key = kc_s: the server's accept |
| `hstun3 hello key` | HKDF info: static-key hello key |
| `hstun3 user hello key` | HKDF info: per-master hello key |
| `hstun3 hello name` | HKDF info: per-hello key of the name block |
| `hstun3 confirm client`, `hstun3 confirm server`, `hstun3 session` | HKDF-Expand info of the three outputs of the key schedule |
| `hstun3 session` (again) | prefix of the transcript hash input (a different primitive, SHA-256) |

PSK is the static key from `secret_files`, or for a per-user client the user key `HMAC(master, "hstun-user-v1" || token)` (derivation unchanged since v2).

Hello keys: `HelloKey(psk) = HKDF(salt = none, ikm = psk, info = "hstun3 hello key", 32)`; `UserHelloKey(master) = HKDF(none, master, "hstun3 user hello key", 32)`.

## Messages

On the ws carrier each message is framed `u8 type | u16 len | body` (types 1 hello, 2 challenge, 3 proof, 4 accept; body at most 256 bytes). On the http
carrier the bodies are POSTed raw: hello to `/o`, proof to `/a`; challenge and accept are the response bodies. Nothing about the carriers changed.

### 1. Hello (client to server)

```
offset  size  field
0       4     magic "HST1"
4       1     version = 3
5       1     carrier id (1 ws, 2 http), informational
6       1     key id = first byte of H(psk)
7       1     flags: 0 name sealed under HelloKey(psk) (static key)
                     1 user token in clear (user key, no hello key)
                     2 user token sealed under the per-master hello key
8       8     timestamp, unix seconds (client clock)
16      32    nonce_c, random
48      32    epk_c, the client's ephemeral X25519 public key
80      N     name block: flags 0 or 2: 32 bytes (16 plaintext + 16 GCM tag); flags 1: the 16 token bytes
80+N    32    mac = Mac3(psk, "hstun3 hello mac", hello[0 : 80+N])
```

Total 144 bytes (flags 0, 2) or 128 (flags 1). Name block plaintext: the client name padded with zeros to 16 bytes (flags 0), or
the 16-byte user token (flags 1, 2; layout in `internal/auth/users.go`). Sealing: `key = HKDF(salt = nonce_c, ikm = hello key, info = "hstun3 hello name", 32)`,
AEAD nonce = 12 zero bytes (the key is unique per hello), additional data = `hello[0:80]`.

Server on receiving a hello (everything below that fails gives **the same answer as a missing path**, nothing else is ever sent):

1. If version byte is 2: accept only if `min_protocol` is 2 (then the v2 flow). Any other version, wrong magic or wrong length: refuse.
2. Candidates: flags 0: the static key with that key id. Flags 1: for each user master, the user key of the token, if its key id matches.
   Flags 2: for each master, try to open the name block with that master's hello key; on success derive the user key and check the key id.
3. The hello MAC must verify under a candidate (constant-time compare; all candidates are tried). For flags 0 the name block must then open.
4. Only now (the client proved the key, so specific reasons may go to the log): `|timestamp - now| <= hello_window` (else log
   `clock_skew` with the difference), user not expired or revoked, and `nonce_c` not in the replay cache (added here, kept 2 x window, cap 262144, memory only).
5. Generate `nonce_s` (32 random bytes) and an ephemeral X25519 key, answer with the challenge.

### 2. Challenge (server to client), 96 bytes

```
0    32  nonce_s
32   32  epk_s
64   32  Mac3(psk, "hstun3 challenge", H(hello) || nonce_s || epk_s)
```

The client verifies the MAC (so an attacker without the key cannot get it past the client), then both sides compute:

```
dh      = X25519(own ephemeral private key, peer's public key)        (error if all zero)
th      = H("hstun3 session" || hello || challenge)                    (hello and challenge exactly as sent, including the MACs)
prk     = HKDF-Extract(salt = th, ikm = dh || psk)
kc_c    = HKDF-Expand(prk, "hstun3 confirm client", 32)
kc_s    = HKDF-Expand(prk, "hstun3 confirm server", 32)
sk      = HKDF-Expand(prk, "hstun3 session", 32)
```

After computing `dh` each side drops its ephemeral private key; `dh` and the ikm are zeroed.

### 3. Proof (client to server), 32 bytes

`proof = Mac3(kc_c, "hstun3 proof", th)`. The server checks it in constant time; a second `Finish` on the same state fails.

### 4. Accept (server to client), 32 bytes

`accept = Mac3(kc_s, "hstun3 accept", th || proof)`. On success both sides hold `sk`. The http carrier appends the session id and the capability tag after the accept
exactly as in 0.9.1 (`capsTag` is keyed by `sk`).

### After the handshake

`sk` is the session key of v2's sealed stream: the seal layer derives one AES-256-GCM key per direction with `HKDF(sk, "hstun2-dial-to-listen" / "hstun2-listen-to-dial")` and
uses a counter as nonce (`internal/seal`). The stream open header keeps version byte 2. The http carrier's per-request tags are keyed by `sk`.

## Negotiation

The client sends a v3 hello (`min_protocol = 2` or `3`). A 0.9.x exit does not parse it (its hello is 55 bytes, version 2) and answers it as it answers any bad hello:
404 on http, a close after 0.5 to 2 s on ws. The client then:

1. if the answer carried a `Date` header more than 20 s away from its clock, shifts its hello timestamps by the difference and retries v3 once;
2. else, unless `min_protocol = 3`, retries once with a v2 hello; if that works and the answer was clean (a 404 or a close, not a timeout) it remembers, for the process, that this exit is old.

An exit with `min_protocol = 3` treats a v2 hello as any bad hello. Sessions log and `/stats` show `proto` 2 or 3.

## What each party learns

| party | sees |
|---|---|
| observer of the outer TLS (no termination) | TLS records only, as for any HTTPS site |
| TLS terminator (CDN, nginx front) | the hello fields in clear: magic, version 3, carrier id, key id, flags, timestamp, nonce, `epk_c`, MAC, and the name block ciphertext (the token itself only if the client has no hello key, flags 1). It then sees the challenge, proof, accept and sealed frames. It cannot decrypt the session, now or after a later key leak. It can replay nothing (nonce cache, window), can drop or answer requests (denial, forced v2 fallback), and can link sessions by key id and timing |
| prober without the key | nothing: every hello it can make gets the missing-path answer; it learns neither the key id nor that the path is a tunnel (the http carrier's other endpoints already answer the decoy 404) |
| prober with the path and a v2-capable exit | the v2 oracle as before (a v2 hello with the right key id gets a challenge) until `min_protocol = 3` |
| holder of a leaked key later | can read hello names and tokens it recorded, can authenticate from now on, cannot read recorded session data |

## Open points for review

- The hello MAC uses the PSK directly as the HMAC key (domain-separated by label) and the PSK is also an HKDF input; the key schedule has no separate "PSK to subkey" step.
- Replay protection before a restart is lost (cache in memory); the window bounds it.
- A hello key shared by all users of a master (flags 2) hides tokens from outsiders only.
- `NoAnswerError.Clean` decides what counts as "an old exit": any end of connection that is not a timeout or cancel.
