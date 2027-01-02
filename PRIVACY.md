# Privacy policy: vZJX Radar Training Sim

Last updated January 1, 2027

This policy covers the vZJX Radar Training Sim: the program, and the relay server that vZJX runs for it. It doesn't cover VATSIM, VATUSA or the vZJX website, which have their own policies.

The sim is for flight simulation only. It isn't affiliated with or endorsed by VATSIM, VATUSA, the FAA or the vice project.

## What we receive

- **From VATSIM, when you log in:** your name and VATSIM ID (CID). You type your password on VATSIM's website, and we never see it. We don't ask for your email address.
- **From VATUSA:** whether you are on the vZJX roster as a home or visiting controller, and your staff roles there.

We use this to decide whether you can use the sim and start sessions, and to keep the relay server secure.

## What is kept, and where

- **On your PC:** a login file with your name, CID, position (such as Home Controller or Mentor) and a login pass from our server. It is `%APPDATA%\ViceTesting\vatsim-login.json`. Your settings, saved sims and log files are in that folder too.
- **On our relay server:** a log of logins, refused requests, and sessions that were started or ended, with the name, CID and time. Old entries are deleted automatically when newer ones need the space.
- **Not kept:** VATSIM's access token is used once to read your name and CID, and then discarded. IP addresses are used to limit connections, but the relay doesn't log them.

Versions up to `v0.15.6-test2` used Discord to host sessions. For those, the server log has the host's Discord username and ID instead.

## During a session

- The sim keeps your microphone on while it is open, and holds the last moment of sound in memory so that the start of a transmission isn't cut off. It only uses the sound around when you hold the push-to-talk key, or test the microphone. Speech is turned into text on your own PC, and the sound isn't sent to us or to anyone else.
- In a shared session, your initials, commands and messages go to the PC of the person hosting it, and others in the session can see them. They pass through our relay server, which doesn't store them.

## Who else is involved

- We don't sell your data, show ads or use analytics.
- vZJX staff who run the relay server can see its log.
- The relay server is rented from Linode (Akamai).
- The program downloads weather and resource files from servers of the vice project. As with any download, they can see your IP address.
- This page and the program's installer are hosted by GitHub, under [GitHub's privacy statement](https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement).

## Security

Logins use HTTPS, and the program's connection to the relay server is encrypted.

## Your choices

- **On your PC:** delete the login file to log out, or the whole folder to remove everything.
- **On our server:** ask vZJX staff what the log has about you, or to have it deleted. Reach them through [zjxartcc.org](https://zjxartcc.org).
- A login that you don't use ends after 30 days.

## Changes

If this policy changes, the new version will be on this page with a new date. Earlier versions are in this repo's history.
