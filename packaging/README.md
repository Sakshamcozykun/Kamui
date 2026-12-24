# Packaging

Kamui release archives are published by `.github/workflows/release.yml` for
every `v*` tag.

- Homebrew tap: https://github.com/Sakshamcozykun/homebrew-kamui
- Scoop bucket: https://github.com/Sakshamcozykun/scoop-kamui
- winget manifest: `packaging/winget` (submitted in
  https://github.com/microsoft/winget-pkgs/pull/516365)

When cutting a new version, update the versioned URLs and SHA256 hashes in the
Homebrew tap, Scoop bucket, and winget manifest after the tagged release
finishes.
