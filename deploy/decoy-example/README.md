Old example decoy site, kept as the fallback for a binary without `hstun decoy` (which generates a much larger,
per-host site; the installer uses it). Example decoy site for `decoy_dir`. Copy it to the exit host (for example `/var/www/hstun-decoy`, root-owned, readable by the
hstun user), then edit the text: a decoy that is identical on every host is itself a fingerprint. Keep it plain static files.
