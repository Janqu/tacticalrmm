# Windows agent signing

`build_agents.py` supports Windows Authenticode signing with your own PKCS#12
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
python3 docker/qdt-rmm/build_agents.py
```

The password is read by `osslsigncode -readpass`; its contents are never passed as
command-line arguments by this script. The build requests a SHA-256 signature and
timestamp, verifies the signed result, then atomically replaces that Windows
artifact. A failed build, signature, or verification preserves the previously
published file. Publication is per artifact, not a transaction over all platforms.
A partial signing configuration fails before building, with no unsigned fallback.

For an internal CA, optionally set `QDT_CODESIGN_CA_FILE` to its PEM trust-chain
bundle for verification. The target Windows clients must independently trust that
CA. The script does not install trust or assume that signing removes SmartScreen
warnings. A certificate on a hardware token/HSM cannot be used as an exportable
PFX; that requires a separate signing-provider integration.

Self-contained checks:

```sh
python3 docker/qdt-rmm/test_build_agents.py
```

Reference: [official osslsigncode command documentation](https://github.com/mtrojnar/osslsigncode/blob/master/osslsigncode.md).
