# Windows agent signing

The Go `build-agents` command supports Windows Authenticode signing with your own PKCS#12
certificate and private key. Without signing configuration it explicitly produces
**unsigned local test builds**. macOS builds remain unsigned: Apple Developer ID
signing and notarization require a separate Apple identity and workflow.

Install `osslsigncode` on the build machine (for example `brew install osslsigncode`
on macOS). Keep the PFX and a file containing its password outside the repository,
Docker build context, and served artifact directory. Make both files owner-only
(`chmod 600`). Export a chosen Keeper attachment only after selecting the intended
certificate; the build does not search, unlock, or extract vault entries.

```sh
export QDT_CODESIGN_PFX=/private/secure/qdt-code-signing.pfx
export QDT_CODESIGN_PASSWORD_FILE=/private/secure/qdt-code-signing-password
# Optional; must be an RFC3161 timestamp service:
export QDT_CODESIGN_TIMESTAMP_URL=http://timestamp.digicert.com
go run ./api/go/cmd/build-agents/main.go
```

The password is read by `osslsigncode -readpass`; its contents are never passed as
command-line arguments by this tool. The build requests a SHA-256 signature and
timestamp, verifies the signed result, then atomically replaces that Windows
artifact. A failed build, signature, or verification preserves the previously
published file. The default local build publishes per artifact, not as a transaction over all platforms.
A partial signing configuration fails before building, with no unsigned fallback.
Run from the repository root on macOS or Linux. Use `--source /path/to/rmmagent`
and `--output /path/to/artifacts` to select other directories. Builds use
`-mod=readonly` so dependency metadata in the source checkout is not rewritten.

For an internal CA, optionally set `QDT_CODESIGN_CA_FILE` to its PEM trust-chain
bundle for verification. The target Windows clients must independently trust that
CA. The tool does not install trust or assume that signing removes SmartScreen
warnings.

## Hardware token (DigiCert EV, SafeNet eToken)

An EV code-signing key cannot leave its token, so there is no PFX. Point the
build at the token through PKCS#11 instead — the same build, signature and
verification steps then apply. PFX and token variables are mutually exclusive.

```sh
# The token PIN, owner-only. Never passed in argv (osslsigncode -readpass).
export QDT_CODESIGN_PASSWORD_FILE=/private/secure/qdt-token-pin
export QDT_CODESIGN_PKCS11_MODULE=/opt/homebrew/lib/opensc-pkcs11.so
export QDT_CODESIGN_PKCS11_PROVIDER=/opt/homebrew/opt/libp11/lib/ossl-modules/pkcs11prov.dylib
export QDT_CODESIGN_PKCS11_CERT='pkcs11:token=QDT;id=%00%01;type=cert'
# Optional; derived from the certificate URI (type=private) when unset:
# export QDT_CODESIGN_PKCS11_KEY='pkcs11:token=QDT;id=%00%01;type=private'
# Legacy alternative to a provider (adds -login):
# export QDT_CODESIGN_PKCS11_ENGINE=pkcs11
go run ./api/go/cmd/build-agents/main.go
```

Prerequisites on the build machine: `osslsigncode` 2.x, a PKCS#11 module for the
token (`opensc` reaches a SafeNet eToken 5110+ FIPS; the vendor client works
too), and either libp11's OpenSSL 3 provider or its legacy engine. The provider
and engine may be given as a module name instead of a path.

Read the token's URIs before configuring, so the right certificate is used — the
leaf certificate, not an intermediate:

```sh
pkcs11-tool --module "$QDT_CODESIGN_PKCS11_MODULE" -O --type cert
```

Query it through the **same module** the build will use: object ids and token
serials differ between modules (OpenSC and the SafeNet client expose the same
token with different encodings), so a URI copied from the other module fails
with a certificate that cannot be found. Vendor client module on macOS:
`/usr/local/lib/libeTPkcs11.dylib`.

Neither provider nor engine is guessed: without one of them the build fails
before compiling, rather than producing an unsigned artifact. Each signature
needs the token present and the PIN correct — a wrong PIN counts against the
token's retry limit, so check the PIN file before a batch build.

Self-contained checks:

```sh
cd api/go
go test -race ./cmd/build-agents
```

The tests simulate the compiler and signing tool to exercise publication failures
and secret handling. They do not validate a real signing certificate or timestamp
service.

Reference: [official osslsigncode command documentation](https://github.com/mtrojnar/osslsigncode/blob/master/osslsigncode.md).

## Complete installer/update releases

With `--release-version VERSION`, the builder requires signing and packages both
Windows architectures using the shared `rmmagent/build/setup.iss`. It signs the
clients, update packages and any Windows SNMP probes, then verifies signatures
and the extracted update payloads. Only a successful complete build creates the
new immutable version directory and manifest; no existing release is replaced.
Inno Setup and a compatible innoextract are required. This mode does not publish
or activate the release. See [the release contract](../../api/go/deploy/AGENT_RELEASES.md)
for the command and public-download gate.
