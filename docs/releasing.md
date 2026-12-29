# Releasing

Pushing a version tag runs [`release.yml`](../.github/workflows/release.yml). It publishes:

- binaries for Linux and macOS (amd64, arm64) and Windows (amd64), with checksums, as a GitHub
  release
- `ghcr.io/jana-han/mcphub` for linux/amd64 and linux/arm64

It needs no stored secrets. The binaries are not signed, so macOS and Windows warn about them.

## Each release

1. In `CHANGELOG.md`, put the changes under a heading with the version, such as `## 0.1.0`. That
   section becomes the release notes.
2. Merge to `main`, and wait for CI to pass.
3. Tag that commit:

```bash
git tag v0.1.0 origin/main
```

```bash
git push origin v0.1.0
```

The release stops if the tag is not `vX.Y.Z`, is not on `main`, or has no changelog section. A tag
with a suffix, such as `v0.2.0-rc.1`, becomes a pre-release and does not move the `latest` image.

## Once, after the first release

GitHub creates the image as private. Open the `mcphub` package's settings from your profile's
Packages tab, and change its visibility to public.
