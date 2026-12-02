# Contributing

Thanks for helping. A few things make changes easy to accept:

- **Open an issue first** for anything bigger than a small fix, so we can agree
  on the approach before you spend time on it.
- **`docs/API.md` is the contract** between the server and the apps. A change
  to the API changes that document in the same pull request.
- **Tests come with the change.** Server: `cd server && go vet ./... && go test ./...`.
  Sidecar: `cd server/ytdl && node --test`. Apps: run the `myTunes` scheme's
  tests in Xcode, or
  `xcodebuild test -project ios/myTunes.xcodeproj -scheme myTunes -destination 'platform=iOS Simulator,name=iPhone 17 Pro'`.
- **No new dependencies** without a good reason. The apps use only Apple's
  frameworks, and the server stays a static, cgo-free binary.
- **Adding a source for requests?** Read [docs/PLUGINS.md](docs/PLUGINS.md) —
  most providers need no change to the server at all.
- After adding or removing an app source file, regenerate the Xcode project:
  `cd ios && python3 scripts/generate_project.py`.

By contributing you agree that your contribution is licensed under the
GPL-3.0, the same as the rest of the project.
