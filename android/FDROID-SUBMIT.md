# Sending PTunnel to F-Droid

The steps the maintainer follows once. Background and the recipe's details: [FDROID.md](FDROID.md).

## 1. Release first

1. Merge the F-Droid work, bump `versionCode` and `versionName` in `androidApp/build.gradle.kts`, write
   `fastlane/metadata/android/{en-US,fa-IR}/changelogs/<versionCode>.txt` (500 characters at most).
2. Tag `ptunnel-X.Y.Z` and push the tag. Check that `android-release` and `android-repro` are green.
3. In `fdroid/org.ptunnel.android.yml` set `versionName`, `versionCode`, `commit: ptunnel-X.Y.Z`, `CurrentVersion`
   and `CurrentVersionCode` to that release (it names the newest release; 0.6.2 / 10 when it was first sent).

## 2. Fork fdroiddata and add the file

```bash
# fork https://gitlab.com/fdroid/fdroiddata in the GitLab web UI first (a gitlab.com account is needed)
git clone --depth 50 https://gitlab.com/<your-gitlab-user>/fdroiddata.git
cd fdroiddata
git checkout -b org.ptunnel.android
cp /path/to/hstun/android/fdroid/org.ptunnel.android.yml metadata/
```

## 3. Check it

In the fdroidserver container (Docker or Podman; the `buildserver` image has the Android SDK set up by
F-Droid's maintainers):

```bash
docker run --rm -it -v "$PWD:/repo" -w /repo registry.gitlab.com/fdroid/fdroidserver:buildserver bash
# inside the container:
fdroid lint org.ptunnel.android          # no output means clean
fdroid rewritemeta org.ptunnel.android   # must not change the file (git diff stays empty)
fdroid readmeta
fdroid build -v -l org.ptunnel.android   # the full build: clones the tag, builds Go, the AAR and the APK
```

`fdroid build` should end with
`build/org.ptunnel.android/android/androidApp/build/outputs/apk/release/androidApp-universal-release-unsigned.apk`.
Compare it with the release: `sha256sum` against the unsigned APK in the `ptunnel-unsigned-release` artifact of the tag's `android-repro` run, or use
`apksigcopier compare --unsigned PTunnel-X.Y.Z-universal.apk <that apk>` against the signed release APK.

Without Docker: `pip install fdroidserver` in a virtualenv runs `lint`, `rewritemeta` and `readmeta` (no SDK needed);
lint wants fdroiddata's `config/categories.yml`, which the fork has.

## 4. Open the merge request

```bash
git add metadata/org.ptunnel.android.yml
git commit -m "New app: PTunnel"
git push -u origin org.ptunnel.android
```

Open the merge request on gitlab.com against `fdroid/fdroiddata` `master` and pick the **App inclusion** template.
Answers for its checklist:

- **Complies with the inclusion policy:** yes. AGPL-3.0-or-later; all dependencies free (AndroidX, Compose
  Multiplatform, Kotlin, kotlinx, ZXing: Apache-2.0; the Go core's modules MIT/BSD/ISC/MPL-2.0/Apache-2.0, vendored);
  no Google Play Services, Firebase, analytics or ads.
- **Original author notified / is the author:** you are the author (upstream is https://github.com/HamidrezaTg/hstun).
- **Related RFP / issues:** none (say so), or link the request-for-packaging issue if one was opened.
- **Builds with `fdroid build`:** yes, paste the last lines of step 3 (and mention the pinned Go srclib and NDK).
- **Fastlane metadata:** in the source (`android/fastlane/metadata/android`, English and Persian, icon included).
- **Anti-features:** none. Mention up front that "Show exit location" makes one request through the tunnel to `ipwho.is`
  (fallback `api.ipify.org`) only when tapped or when the user turned it on after connecting (off by default), and that the app has no servers of its own: users connect to their own hstun exit with a
  pair code.
- **Reproducible build:** say that `Binaries:` and `AllowedAPKSigningKeys:` will follow once F-Droid's build has been
  compared with the signed release (FDROID.md, "Reproducible builds"), or add them now if that comparison is done.

Reviewers often ask for changes in the MR; the CI pipeline there runs lint, rewritemeta and a build.

## 5. After it is merged

- New `ptunnel-X.Y.Z` tags are picked up by F-Droid's checkupdates (usually within a few days).
- A changelog for every versionCode, the same versionName/versionCode rules as today.
- When Go, NDK or JDK change, update the recipe in fdroiddata in the same release (FDROID.md).
