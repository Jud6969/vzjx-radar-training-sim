<p align="center"><img src="cmd/vice/icons/vzjx/zjx-logo.png" alt="Jacksonville ARTCC logo" width="200"></p>

# vZJX Radar Training Sim (vice) --- TESTING NOT COMPLETE

A radar training simulator for the Virtual Jacksonville ARTCC (vZJX) on VATSIM, based on vice.

**This is an experimental repo.** It is a modified version of [vice](https://github.com/mmp/vice), the ATC simulator by Matt Pharr and the vice contributors, changed by Jud6969 since 2027-01-01. I claim nothing here as my original work. It isn't an official vice build, so don't report its problems to vice.

All of it, including the changes, is under vice's license, the GNU General Public License v3.0 (`LICENSE.txt`), with no warranty. `NOTICE.txt` states the changes and `CREDITS.txt` holds vice's credits.

The source code of each release is in this repo, under the tag of the same name. The About window in the program links here. Anyone may share and change the program and its source code.

**This is not an official VATSIM product.** It is made by and for vZJX. It is not affiliated with or endorsed by VATSIM, VATUSA or the FAA, and VATSIM only provides the login.

What it does with your data is in the [privacy policy](PRIVACY.md).

## What is different

- **Multi-controller sims run on the host's PC.** Nothing runs until the host picks "Create a sim that others can join" in vice's New Simulation window. That starts the server inside vice and connects it to a relay server, so the host needs no open port. Others see the sim in the same window and join as usual.
- **It needs a VATSIM login**, which it checks at every launch. Home and visiting controllers on the vZJX roster at VATUSA can practice solo and join shared sessions. Only Training Staff can start shared ones: controllers with the role INS, MTR, TA, ATM or DATM at ZJX, or listed under `VATSIM_STAFF` in the relay's settings. vice keeps the login in `%APPDATA%\ViceTesting\vatsim-login.json`. If the relay is down, a check from the last 24 hours counts.
- **Ground and clearance delivery practice (S1) at Hilton Head**, under SAV in the New Simulation window. Pilots call for clearances, taxi and flight following, by voice or typed, and the view and the flight plan window follow CRC's. A session ends with a report, which is saved on the student's PC only (`%APPDATA%\ViceTesting\Reports`). The code is in `ground/`, `tower/`, `sim/ground*.go` and `speech/stt/phraseology_ground.go`.
- **Only one shared session runs at a time.** While someone hosts, nobody else can, and only the host can create its sim.
- **Hosting stops** when the host quits vice, or 30 seconds after the last controller has left.
- **It installs next to a normal vice**, as "vZJX Radar Training Sim", with its own settings folder (`%APPDATA%\ViceTesting`).
- Weather still comes from the official vice server, and the resource files from vice's own storage. It sends no voice recordings, flight records, crash reports or Discord activity to anyone.
- It doesn't offer updates to official vice releases.

The code for this is in `hosting/`, `server/shared.go` and `client/remotes.go`.

## Relay server

`cmd/vicerelay` runs on the relay server as the service `vicerelay`, and only needs TCP port 47400 open. `cmd/vicerelay/deploy.sh root@server` builds it and copies it there, and `vicerelay-activate`, run on the server, starts it. Run that after a change to its settings too. Its log (`journalctl -u vicerelay`) shows who hosted and who was refused.

Logins go through the relay too, since VATSIM requires a secret that the program can't have. Its settings go in a file like `.env.example`: `.env` here for testing, and `/etc/vicerelay/vatsim.env` on the relay server, which only root should be able to read.

The client comes from a VATSIM organization, with the redirect URL `http://localhost:47480/callback`. With the URL `https://auth-dev.vatsim.net` and a client from there, VATSIM's test accounts work instead: instructors and up are Training Staff, and observers to C3 can only play solo and join. Everyone knows their passwords, so only use that on a relay of your own, such as `go run ./cmd/vicerelay -listen 127.0.0.1:47401` with the program's `-server 127.0.0.1:47401` and that relay's key in `hosting/client.go`.

The relay's public key is in `hosting/client.go`, and a new installer is needed after a change to it. Its private key stays on the relay server, in `/var/lib/vicerelay`, and also signs the logins.

## Building

Push a tag such as `v0.15.6-test1`. GitHub builds the Windows installer and puts it on the Releases page. Changed files under `resources/` can't be shipped this way, because installed copies download them from vice's storage; the build stops if there are any.

`go test ./hosting` tests hosting through a relay of its own, and `VICE_LIVE_RELAY=1 go test -v -run TestLive ./hosting` checks the real one.

## Updating from vice

The `upstream` branch holds unmodified snapshots of vice. To update, commit a new snapshot there and merge it into `main`.

---

The original README follows.

vice
====

![vice icon](https://github.com/mmp/vice/blob/master/cmd/vice/icons/generic/vice-icon-256.png?raw=true)

*A fun folly writing an ATC simulator*. See the [vice
website](https://pharr.org/vice) for more information and documentation
about how to use vice.

[<img src="https://flathub.org/api/badge?locale=en">](https://flathub.org/en/apps/io.github.mmp.Vice)

[<img src="https://github.com/mmp/vice/actions/workflows/ci.yml/badge.svg">](https://github.com/mmp/vice/actions/workflows/ci.yml)

# Building vice

To build *vice* from scratch:
- First make sure that you have a recent *go* compiler installed: ([go compiler downloads](https://go.dev/dl/))
- Make sure that you have [git lfs](https://git-lfs.com) installed and run `git lfs install`
- Clone the *vice* repository to a folder on your computer. Note that you must use the `--recursive` flag so that you also check out submodules that *vice* requires:
```bash
$ git clone --recursive https://github.com/mmp/vice.git
```

If you accidentally clone *vice* without using ``--recursive`` (or to update the source tree after a new submodule has been added, 
run `git submodule update --init --recursive`.

## Windows

To build *vice*, you must also have the *mingw64* compiler installed.  Make sure
that your `PATH` environment variable includes the *mingw64* `bin` directory.

Next, make sure that [SDL](https://www.libsdl.org) is installed on your
system. You may build it from source, though installing prebuilt binaries
is easier.  You can download [prebuilt binaries](https://github.com/libsdl-org/SDL/releases/download/release-2.24.0/SDL2-devel-2.24.0-mingw.zip)
from the [libsdl releases page](https://github.com/libsdl-org/SDL/releases/tag/release-2.24.0).
  
You will then need to set the following environment variables, with **INSTALL**
in the following replaced with the directory where you installed `SDL2-devel`:
  * `CGO_CFLAGS`: `'-I INSTALL/SDL2-2.24.0/x86_64-w64-mingw32/include'`
  * `CGO_CPPFLAGS`: `'-I INSTALL/SDL2-2.24.0/x86_64-w64-mingw32/include'`
  * `CGO_LDFLAGS`: `'-L INSTALL/SDL2-2.24.0/x86_64-w64-mingw32/lib'`

To build *vice*, run the command `./build.bat` from a command shell in the repository directory.

## Mac OSX

If you have [homebrew](https://brew.sh) installed, running `brew
install sdl2` will install SDL2. Otherwise, consult your package manager
documentation or install [SDL](https://www.libsdl.org) from source.

From a command shell in the repository directory, run `./build.sh` to build a *vice* executable.

## Linux

On Ubuntu, `sudo apt install xorg-dev libsdl2-dev` will install the necessary libraries.
Then, from a command shell in the repository directory, run `./build.sh` to
build a *vice* executable.

### Vulkan
For better speech to text performance, you can compile vice with vulkan support if you have a vulkan compatible gpu.
On Ubuntu, in addition to the above dependencies, install `libvulkan-dev` and then run `./build.sh --vulkan`.

## Docker

Docker can be used to build a binary without installing build time dependencies. To build via docker run `make docker`.
Vice will be compiled in a container and then the resulting binary will be copied to your local machine.

## Release Builds

For *vice* releases, there are a few more steps in the build process so
that the executable has an icon and that OSX builds are universal binaries
that run on both Intel and Apple CPUs.  See the scripts in the
[osx](https://github.com/mmp/vice/tree/master/osx) and
[windows](https://github.com/mmp/vice/tree/master/windows) directories for
details.  See also the [github workflow for the Windows
build](https://github.com/mmp/vice/blob/master/.github/workflows/ci-windows.yml)
for details about how the Windows *vice* installer is created.
