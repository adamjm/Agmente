# Send the app to your phone from anywhere

The Mac builds the app, signs it with an App Store Connect API key and sends it to TestFlight. The phone installs it over the internet. The key replaces the Apple ID sign-in in Xcode, which macOS hides while the screen is locked (D-174).

| Step | Who | Where | How often |
| --- | --- | --- | --- |
| 1. Make the key | You | Phone, Safari | Once |
| 2. Put the key on the Mac | You | Phone, then the Mac | Once |
| 3. Make the app entry and add yourself | You | Phone, Safari | Once |
| 4. Release | The script | Mac | Each update |

The Mac must be on and online. The screen may be locked. A step marked **verify** has not been run with a real key yet.

## 1. Make the key

1. Open [App Store Connect](https://appstoreconnect.apple.com) in Safari. Go to **Users and Access**, **Integrations**, **App Store Connect API**, **Team Keys**. If it asks you to request access first, do so.
2. Add a key. Name: `acpcode-testflight`. Access: **Admin**.
3. Note the **Issuer ID** above the list. It is not a secret.
4. Download the key, a file named `AuthKey_<key id>.p8`. Apple offers it once. Do not rename it, open it or paste it anywhere.

Why Admin: the script lets Apple hold the distribution certificate, and other developers report that a key with less access is refused with "Cloud signing permission error". Apple's pages do not say which role is needed (**verify**).

**What this key can do.** It acts on every app in your developer account, not only this one: Apple does not limit a team key to one app. Treat it like a password. If it may have leaked, revoke it on the same page. That takes effect for good, and you make a new one.

## 2. Put the key on the Mac

Save the file to iCloud Drive on the phone. On the Mac, with your own key id and issuer id:

```bash
node scripts/testflight.mjs install-key "$HOME/Library/Mobile Documents/com~apple~CloudDocs/AuthKey_KEYID.p8" --issuer ISSUER_ID
```

It checks the file, moves it to `~/.appstoreconnect/private_keys` where only your user can read it, and removes the copy in iCloud Drive. Then delete it on the phone too: **Files**, **Browse**, **Recently Deleted**.

If you are at the Mac, download the key there instead and give the script that path. It then never passes through iCloud.

Check it:

```bash
node scripts/testflight.mjs status
```

## 3. Make the app entry, once

Apple's API cannot make one. The app ID has to exist first, so build once. This uploads nothing:

```bash
node scripts/testflight.mjs build
```

Then on the phone, in App Store Connect:

1. **Apps**, **+**, **New App**. Platform iOS. Bundle ID `com.adammakarucha.acpcode`. Any free name. Any SKU.
2. Open the app, **TestFlight**, **Internal Testing**, **+**. Make a group, leave automatic distribution on, and add yourself. Internal testers need no review by Apple.
3. Install the TestFlight app on the phone and accept the invitation.

## 4. Release

```bash
node scripts/testflight.mjs release --yes
```

It builds, uploads and waits until Apple has processed the build. The phone then offers the update. `--yes` is needed because it sends the app to Apple.

- It builds what is in this folder. App files that are not committed stop it, unless you add `--allow-dirty`.
- Each build gets a number higher than any Apple has seen. The project file is not changed.
- Builds are marked for internal testing only, so they cannot go to the App Store or to outside testers.
- A TestFlight build stops working after 90 days. Release again before that.
- Logs, the archive and the build are in `~/Library/Caches/acpcode-testflight`. Delete the folder to free the space.

**Starting it while away.** Ask Claude in a session on this Mac. Over SSH it may stop with a signing error, because the login keychain is locked there (**verify**). Do not run it from an ACP Code session: that agent is sandboxed and cannot read the key, which is intended.

## When it fails

| Message | Do |
| --- | --- |
| Apple refused the key | It was revoked, or the issuer id is wrong. Run `install-key` again |
| The key has too little access, or Cloud signing permission error | Make a key with Admin access |
| There is no app entry yet | Step 3 |
| Apple refused build N | Read Apple's email. If it names `NSPrivacyAccessedAPICategoryDiskSpace`, see below |

`ACPCode/PrivacyInfo.xcprivacy` tells Apple why the app uses its settings store and file dates. Apple does not accept an app without these reasons. A linked library, `swift-system`, also contains a disk-space call that the app does not make. It is not declared, because no reason would be true. If Apple objects, the library has to go or bring its own manifest.

## Options that were not chosen

| Option | Why not |
| --- | --- |
| Apple ID sign-in in Xcode | Needs an unlocked screen |
| GitHub Actions | Works with the Mac off, but an Admin key would be stored with a public repository. Look at it again if the Mac is often off |
| Xcode Cloud | Set up in Xcode with a signed-in account, and Apple's machines get the repository |
| A link to install directly (ad hoc) | Needs a public web host for the app and every device registered |

Sources: [creating API keys](https://developer.apple.com/documentation/appstoreconnectapi/creating-api-keys-for-app-store-connect-api), [tokens](https://developer.apple.com/documentation/appstoreconnectapi/generating-tokens-for-api-requests), [apps cannot be created](https://developer.apple.com/documentation/appstoreconnectapi/apps), [required reasons](https://developer.apple.com/documentation/bundleresources/describing-use-of-required-reason-api), [TestFlight](https://developer.apple.com/help/app-store-connect/test-a-beta-version/testflight-overview/), read 2026-12-27. The role report: [kobersky.eu](https://kobersky.eu/post/ios-ci-cloud-signing-admin-key).
