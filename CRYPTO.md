# Cryptography

The embedded authoring UI stores its configuration, including API credentials,
inside the PQBox-backed llm-connect sealed store. Historical plaintext settings
are removed only after a successful sealed write. Without a usable encrypted
store, new credentials remain in memory; the UI reports failed persistence.
The browser key is in IndexedDB and is not a defense against a compromised
browser origin or complete profile copy. Existing plaintext backups cannot be
cleaned remotely; rotate credentials that were previously persisted in clear.

The embedded ESM bundle is rebuilt from the committed npm lockfile. It does not
fetch scripts from a CDN. Transport security remains the platform's TLS.
