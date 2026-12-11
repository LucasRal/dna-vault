# Crypto notes

Short entries on the encryption used in the portal, in the order they came up.
Each entry says where it first appears in the code.

## Where encryption happens, and what that buys

The file is encrypted in the browser, before anything is sent. The platform,
the lab and the DNA only ever hold ciphertext. This is rule 1 of the project.

What it buys: a break-in anywhere on the server side yields unreadable bytes.
The operator of the platform cannot read the files either, which is a stronger
promise than "we will not look".

What it costs: nobody can help a customer who loses the key.

First seen: `portal/src/lib/crypto.ts` (lesson 5.1).

## AES-GCM

AES is a block cipher: with a key, it turns 16 bytes into 16 other bytes. A
"mode" is the recipe that turns that small block into the encryption of a file
of any length. GCM is a mode that does two jobs at once.

| Job | How | What you get |
| --- | --- | --- |
| Secrecy | AES encrypts a counter (IV+1, IV+2, ...), giving a stream of random-looking bytes that is XORed with the file | Ciphertext exactly as long as the file: no padding |
| Integrity | A 16-byte tag is computed from the key, the IV and every byte of the ciphertext | Any change is detected at decryption |

Doing both together is called authenticated encryption. Older modes (CBC, CTR
alone) only give secrecy: an attacker who cannot read the file can still flip
bits in it, and decryption happily returns the damaged result.

"256" is the key length in bits: 32 random bytes.

What we store and send:

```text
[ IV: 12 bytes ][ ciphertext: same length as the file ][ tag: 16 bytes ]
```

So an encrypted file is always 28 bytes longer than the original.

First seen: `encryptFile` in `portal/src/lib/crypto.ts`.

## The IV

IV means initialization vector; it is also called a nonce ("number used
once"). It is the starting point of the counter.

- **It is not secret.** That is why it can sit in front of the ciphertext.
- **It must never repeat with the same key.** Same key and same IV means the
  same stream. XOR two such ciphertexts and the stream cancels out, leaving
  the XOR of the two files. It also lets an attacker forge tags.
- **So it is random, fresh for every encryption**, from the browser's secure
  generator (`crypto.getRandomValues`). 12 bytes is the size GCM is built for.

Here every file also gets its own key, so one key meets one IV, ever. The
random IV is still what makes two encryptions of the same file different,
which a test checks.

First seen: `encryptFile` in `portal/src/lib/crypto.ts`.

## The tag

The tag is 16 bytes at the end. To decrypt, GCM first recomputes the tag from
what it received. If one bit of the IV, the ciphertext or the tag changed, the
two tags differ and decryption **fails**. It returns no bytes at all.

- It needs the key, so only the customer's browser can check it. The SHA-256
  checksums along the way are checked by servers; the tag is the one check
  that no server can perform, or fake.
- It is the last step of rule 5 (corrupted data is never delivered): bytes
  that are not exactly what was encrypted are refused in the browser.
- Web Crypto reports only "OperationError", whether the key or the data is
  wrong. Saying which would help an attacker.

A checksum (SHA-256) and a tag are not the same thing. Anyone can compute a
checksum, so it only catches accidents. A tag needs the key, so it also
catches a deliberate change.

First seen: `decryptFile` in `portal/src/lib/crypto.ts`.

## Why a key file

The key is 32 random bytes. Nobody can remember that, and the platform must
not keep it: whoever holds both the file and its key can read the file. So the
key lives with the customer, as a small file they save:

```json
{
  "version": 1,
  "algorithm": "AES-GCM-256",
  "key": "…44 characters of base64…",
  "package_id": "3f2b8c1e-5d4a-4f6b-9c7d-8e9f0a1b2c3d",
  "file_name": "report.pdf"
}
```

- `version` and `algorithm` let a later page refuse a file it does not
  understand, instead of guessing.
- `package_id` and `file_name` match a key to its package months later.
- Base64 writes 3 bytes as 4 printable characters, so binary data fits in
  JSON.

The page saves the key file **before** it allows the upload, and asks for a
confirmation. Otherwise a closed tab could leave an uploaded file whose key
exists nowhere. That is also why the browser chooses the package id: the key
file must name its package before the platform has seen anything.

First seen: `exportKeyFile` in `portal/src/lib/crypto.ts`; the order of steps
is in `portal/src/components/upload-panel.tsx`.

## Why the route handler

The API wants a bearer token. Anything shipped to a browser is public, so the
token cannot be in the page. The browser calls a route handler on the
portal's own origin, with no credential, and the handler adds the token on
the server:

```text
browser --(encrypted bytes)--> portal server --(+ token)--> API
```

Two secrets, in two places that never meet:

| Secret | Where it lives | Who never has it |
| --- | --- | --- |
| The encryption key | The browser, then the key file | Every server |
| The API token | The portal's server environment | The browser |

Other effects: the API needs no CORS rules and is not reachable from browsers;
the body is streamed through, never held whole in the portal's memory; and the
handler builds its outgoing request from scratch, so a cookie or a forged
`Authorization` header from the browser goes no further.

In code, the separation is structural: `uploadPackage` is not given the key,
so it could not send it even by mistake. A test still searches the bytes
actually sent for the key in five encodings.

First seen: `portal/src/app/api/packages/route.ts`, `portal/src/lib/upload.ts`.

## What the platform still learns

Encryption hides the content, not everything about it:

- the size (the ciphertext is the file's length plus 28 bytes);
- the file name, which is sent as it is to show in the list;
- when it was uploaded, and by whom.

The checksum sent is of the encrypted bytes, not of the file: a checksum of
the plain file would let the platform recognise a known document.

First seen: the "What leaves this browser" list in `portal/src/app/page.tsx`.
