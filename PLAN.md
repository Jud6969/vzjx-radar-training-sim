# vZJX Radar Training Sim: feature plan

> **On hold since 2027-01-01.** The tower side comes first: clearance delivery and ground practice for S1, then tower for S2, then combined positions. The unfinished steps below are for later. C1 (center) training is out of scope for now.

Goal: training staff host private sessions, students join, and it replaces sweatboxes for approach and center training. Steps run easiest first, unless a later one depends on them. Nothing here is built yet unless it says so.

## Step 1: Only ZJX, F11, DAB, JAX and SAV (done, in the next build)
- **Keep 18 scenario files:** 14 for ZJX (60 scenarios), plus F11 (19), DAB (2), JAX (4) and SAV (4). Remove the other 150, with their briefs and video maps.
- **Keep every facility configuration file,** because ZJX hands off to neighbors, plus shared data like airports and voices.
- I tried loading just these five: all 89 scenarios loaded with no errors.

## Step 1b: Remove emergency aircraft (done, in the next build)
- Take out the emergency rate slider, the manual emergency button, the emergency events file and the code that runs them.
- No aircraft will declare an emergency, whether at random or on request.
- Saved sims and scenario files that still mention an emergency rate keep loading; the setting is ignored.
- **Stays:** the scope's own alerts for 7500, 7600 and 7700, since those are part of STARS and ERAM, and ordinary go-arounds.
- Before removing anything, check that no other feature uses the same code. Then run the tests and a sim to confirm none appear.

## Step 1c: Developer mode (done, in the next build)
- One checkbox in Settings, **off by default**. It's saved per PC, and turning it off hides everything below and stops anything still active.
- **Aircraft internals:** the `?` command that copies an aircraft's full internal data, and the summary shown when you hover over an aircraft while paused.
- **Scope drawing commands:** `.ROUTE`, `.DRAWROUTE`, `.BOUNDS`, `.VFR`, `.WIND` and the ERAM debugging shortcut (Ctrl+Shift+G).
- **Settings:** the "Facility Engineering" section, with the overlay folder and simulation logging, plus any drawing-adjustment controls in the ERAM settings.
- **Voice details:** the last transcription, its timing and the decoded command. The microphone test stays visible to everyone.
- An overlay folder that's already set keeps working while the section is hidden, so your scenario files don't disappear.
- In a shared session, students can't use the aircraft internals even with developer mode on, since they show what a pilot will do next.
- Crash logs and startup options stay as they are, since they don't show in the app.

## Step 1d: Settings cleanup (done, in the next build)
- **Remove "Update Discord activity status",** with its first-run question and the code that reports your status to Discord.
- **Remove "Send voice recordings and flight records to the vice server",** with its first-run question and all the code that sends them. Today these go to whoever hosts the session, not to the official vice server.
- Crash reports also stop going to the host. They're still saved in the log folder on your own PC.
- **Move to Launch Control:** "Do not show scenario briefs at the start of scenarios" and "Enable tower initiated go-arounds".
- Go-arounds affect everyone in the session, so after step 2 only the host and instructors can change them.
- Your current choices for the two moved settings carry over.
- Weather and resource files still come from vice's own servers, since the app needs them.

## Step 1e: Rename to "vZJX Radar Training Sim (vice)" (done, in the next build)
- New name, icon and GitHub repo name are in. They show up in the app after the next build.

## Step 1f: VATSIM login to open the program (built, needs VATSIM's approval before release)
- **First launch:** after the notice, a "Log in with VATSIM" window appears. Nothing else opens until it's done: no menu, no solo play and no saved sim.
- **The window says:** "You must be a vZJX home or visiting controller to use this software. You must be part of the vZJX Training Staff to start a session, solo or multi-controller."
- **Who gets in:** home and visiting controllers on VATUSA's vZJX roster. Only Training Staff can start anything: roles INS, MTR, TA, ATM or DATM at ZJX, or a CID that we add by hand.
- **Before release:** vZJX needs a VATSIM organization and an approved login key. The test accounts only work on a private test relay.
- **What others see:** home and visiting controllers get a join screen only. They can't create a session, play solo or open a saved sim.
- **Everyone else** sees why they were refused, with "Try another account" and "Quit".
- **Every launch checks again,** using the saved login, so people normally log in only once. Someone who leaves the roster or loses the role is locked out the next time they open it.
- **If VATSIM, VATUSA or the internet is down,** a check that passed in the last 24 hours still counts.

## Step 2: Roles (medium)
- **Training Staff:** the only people who can start sessions, **solo or multi-controller**, sign in as instructor or publish scenarios.
- **Home and visiting controllers:** can only join. The home role stops being the hosting role.
- **No solo practice for students, on purpose:** a lot is still missing from the sim, so using it without official supervision could teach bad habits. Features added later may change this, so who can play solo is one setting in the code that's easy to switch.
- **Everyone else:** asks to join and waits for approval (step 3).
- **Everyone logs in with VATSIM,** not just hosts and instructors, and has to be on the vZJX roster. Step 1f makes that part of opening the program.
- The Linode checks the instructor's role and tells the host's vice, so an edited app can't fake it.
- Students lose the session controls: pause, speed, traffic, manual launches and deleting all aircraft.

## Step 3: Locked sessions, approval queue and seats (medium)
- **Every session is locked.** There are no public sessions and no way to turn this off. The list shows only that a session is running, not its traffic or who's in it.
- **Asking to join:** log in with VATSIM, enter your OIs and ask. After the first time, vice remembers the login. You wait in the queue and see and hear nothing until you're let in. The sim password option goes away, since approval replaces it.
- **The queue:** Training Staff in the session see each person's OIs and their VATSIM name and CID, with Approve and Deny, and hear a sound when someone new asks.
- **On approval, staff assign a TCP and a seat:** student, observer or instructor (step 7b adds RPO). There can be several of each, even on the same TCP.
- **Student:** works the TCP. Several students on one TCP share control of it.
- **Observer:** sees and hears that TCP, but can't change anything.
- **Instructor:** can command only that TCP's aircraft, not every aircraft as today. This seat still needs the Training Staff role, checked through VATUSA.
- Staff can change someone's seat or TCP, or remove them, at any time. Denied or removed people can't ask again in that session unless staff allow it.
- If someone drops, they get their seat back for a few minutes without asking again.
- OIs are typed in, but the VATSIM name comes from the Linode's check, so nobody can fake it. Two people can't use the same OIs at once, and blocks follow the CID.
- If positions are combined or split, seats follow the TCP.

## Step 3b: Students pan and zoom the real STARS way (easy, after step 3)
- **Turned off on STARS for students:** dragging with the right mouse button to pan, and scrolling over the scope to zoom.
- **Still works:** RANGE, PLACE CNTR and OFF CNTR on the STARS toolbar (the DCB), including scrolling to change a selected setting such as RANGE, and the matching keyboard commands.
- **Applies to** student seats in shared sessions. Instructors and observers keep the mouse shortcuts.
- Playing alone keeps them too, unless you turn on a "practice as a student" option.
- **ERAM doesn't change.**
- If a student tries the mouse shortcut, nothing moves. A short message the first time points them to RANGE and PLACE CNTR.

## Step 4: IFR clearances, reroutes and practice approaches (medium to hard)
- **Today:** VFR pilots only ask for flight following, and there are no practice approaches. A go-around flies a set heading and altitude, not the published missed approach.
- **Pop-up IFR:** a VFR pilot calls with position, altitude, destination and request. You give a squawk and a clearance, and they become IFR once cleared. Some call because of worsening weather.
- Until cleared, they stay VFR. If you say unable or standby, they remain VFR and may ask again.
- **Full IFR clearances and reroutes, in one transmission:** clearance limit, route, altitude, frequency and squawk. Example: "Cleared to the Jacksonville airport via radar vectors, maintain 5,000."
- **Routes:** radar vectors, direct, fixes, airways, SIDs and STARs, "then as filed", and a new destination. Today vice only takes single changes, such as direct to a fix or joining an airway.
- The pilot reads the whole clearance back, flies it, and asks again about any part they missed. With radar vectors, they hold their heading until you give one.
- Works for pop-ups and for aircraft already IFR. The flight plan updates to match, so the datablock and the next controller see the new route.
- Voice and keyboard both work. Pilots can also ask for a reroute, for weather or a new destination.
- **Practice approaches, VFR or IFR:** pilots ask for a specific approach and say how it ends: low approach, touch-and-go, stop-and-go, the option or full stop.
- **Afterward:** they fly your climb-out instructions or the published missed approach, then come back for the next one or leave.
- VFR practice stays VFR: "maintain VFR", "practice approach approved" and "no separation services" work by voice and keyboard.
- Pop-ups, practice approaches and pilot reroute requests each get a rate slider, like flight following, and a button so an instructor can trigger one.
- Start with F11, DAB, JAX and SAV airports, where this traffic fits best.

## Step 4b: Class B and C transitions (medium)
- **Today:** VFR aircraft route themselves around Class B and C, so nobody asks to come through. The app already has both airspace boundaries.
- **New traffic:** VFR pilots call before the boundary with position, altitude and request: through the airspace, over the airport, or to an airport inside it.
- **Class B (Orlando) needs a clearance:** "Cleared through the Bravo, maintain VFR at 2,500." Without those words, the pilot stays out, even with radio contact and a squawk. Pilots also ask if they're unsure they were cleared.
- **Class C needs two-way radio contact:** answering with their callsign is enough to enter, even "N123AB, standby". "Aircraft calling, standby" isn't, and neither is "remain outside Charlie airspace".
- **Your instructions:** a route, heading, landmark or altitude through the airspace, and "resume own navigation" or frequency change when they leave.
- While they wait, pilots circle or go around the edge. If the wait is too long, they give up and go around.
- Optional pilot mistake: entering without permission, off by default, and instructors can trigger it.
- Has its own rate slider, and works by voice and keyboard. Start with the Class B and C airports in F11, DAB, JAX and SAV.

## Step 4c: Strict frequencies (medium)
- **Today:** pilots switch correctly whatever frequency you say, or if you say none. A spoken frequency for another controller is ignored.
- **The frequency decides where the pilot goes.** "Contact tower 118.300" goes in as `FC118.300` and shows that way in the messages. The pilot reads back exactly what you said.
- **Right frequency:** they switch and check in with whoever works it.
- **Wrong frequency:** they go there, get no answer, and come back after a short while: "nobody on 118.3, say frequency again". If it belongs to another controller, they check in with that controller instead.
- **No frequency given:** "contact Jax Center", or a student typing `FC` alone, gets "what frequency?" and they stay with you.
- **Name and number don't match,** such as "contact tower" with a center frequency: the pilot goes to the number you gave.
- **Combined positions:** any frequency that controller is covering works.
- 118.3, 118.30 and 118.300 all count as the same frequency. Numbers that aren't real aviation frequencies get "say again".
- **Frequency data:** every position in F11, DAB, JAX, SAV and ZJX already has one. Tower frequencies aren't in vice, so I'd add them for these airports from FAA data, and you'd check them.
- **Typed override, for instructors and solo play:** `FC` alone sends the pilot to the right controller, and `TO` to tower. `FC118.300` sends them to that frequency. The pilot always complies, with no "say again".
- Instructors can use it on any aircraft on their TCP, including one the student is working. It also brings back a pilot who went to a wrong frequency.
- Spoken instructions stay strict for everyone, solo included. Students can type `FC118.300` too, but it has to be the right frequency.
- Students can look up frequencies in the scenario info window.
- Speech recognition has to hear numbers reliably. If it isn't sure, the pilot says "say again" rather than going to the wrong place.

## Step 5: Everyone on a TCP hears the same pilots (medium)
- Today only one person's vice plays each pilot call, and only the person who gave a command hears the readback.
- The host will announce each pilot transmission, and every PC on that TCP plays it at about the same time, in the same voice.
- The frequency is shared: pilots wait while anyone on that TCP is talking.

## Step 6: TCP radar sync (medium to hard)
- **Shared by everyone on the TCP:** datablock type and position, leader lines, J-rings and cones, point-out and alert acknowledgements, and quick looks.
- Scratchpads, handoffs and flight plan changes are already shared.
- **Stays your own:** zoom, center, brightness, maps and window layout. An optional "follow" button copies the controller's view.
- Covers STARS and ERAM. Late joiners get the current picture, and observers only receive.

## Step 7: Live voice and radio effects (hard)
- Push-to-talk sends your voice to everyone on that TCP, through the host and the Linode. Speech recognition still runs on the speaker's PC.
- **Effects:** radio filter, static, key clicks, and a squeal when two people talk at once. Blocked calls reach the pilot garbled, so they ask "say again".
- Voice is compressed to keep the Linode's traffic small. I'll measure delay and load with several people before calling it done.

## Step 7b: RPO seat, a person playing the pilots (medium to hard, after step 7)
- **New seat: RPO.** They talk as the pilots on their TCP over the live voice, with the same radio effects as everyone else.
- **Which aircraft:** take one, several or all on that TCP. The simulated pilots keep the rest, and never talk for an aircraft an RPO has. More than one RPO can share a TCP.
- **Talking:** select an aircraft and hold push-to-talk. Everyone sees which callsign is speaking, and its datablock can highlight for the instructor.
- **Flying:** the RPO hears the instruction, reads it back and types the command, so mistakes are possible, as with a real pilot. An optional "auto-fly" has vice carry out what it heard, leaving only the talking to the RPO.
- **RPO panel:** aircraft list with altitude, heading, speed, route, frequency and last instruction, plus who is calling and what they'd want to say.
- RPOs can start their own calls: check-ins, requests, pop-ups and wrong readbacks.
- If an RPO leaves or hands an aircraft back, the simulated pilot takes over.
- Training Staff assign the RPO seat from the same queue. It doesn't give instructor powers such as pause or traffic.
- Today's combined "instructor/RPO privileges" checkbox is split into these two separate seats.

## Step 8: Instructor override (medium, after step 7)
- Hold an override key to cut in: the student's microphone is blocked and the pilots hear the instructor.
- A second key talks privately to the student, without pilots hearing.
- Everyone on the TCP sees when override is on. More realism comes later.

## Step 9: Shared scenario library (medium)
- Training Staff press "Publish scenario". The Linode checks their role and keeps the last few versions.
- Hosts see published scenarios in the menu, and students get the right version when they join.
- Nothing above needs this, so it can move earlier if you want it sooner.

## Step 10: Landlines (placeholder, details to come)
- **Controller to controller:** call another person in the session on a landline, by position. Only the people on the call hear it, not the pilots or the frequency.
- **Controller to AI:** if nobody is working the position you call, a simulated controller answers. What they can do, such as handoffs, point-outs, releases and approvals, waits for your specifics.
- **Two panels:** RDVS for the TRACONs (F11, DAB, JAX, SAV) and VSCS for ZJX center, each with its own layout and limits.
- **Build order:** controller to controller first, since it reuses step 7's voice, then AI. Instructors and observers on a TCP hear its landline calls too.
- Size unknown until the details are in.

## Step 11: Controller replay (medium to hard)
- Play a past session back on the scope, as a chosen TCP saw it: traffic, datablocks, handoffs and the step 6 display settings.
- Play, pause, change speed, drag a timeline, and jump to events such as a handoff, a command or a separation loss.
- **Communications:** pilot calls and commands are saved as text. Live voice and landlines are saved as audio, lined up with the picture.
- Recordings stay on the host's PC, and the host can export one to share. Everyone sees a "recording" notice, and the host can turn voice recording off.
- Old recordings are deleted after a set time, so they don't fill the disk.
- It only plays back. Going back to a moment and taking over from there is save points, listed under Later.
- Comes after steps 6 and 7. Landline audio is added with step 10.

## Step 12: Better flight strips (placeholder, details to come)
- Flight strips stay, button included, and nothing about them changes until you give the specifics.
- Today there's a strip window where you can write notes on a strip and pass it to another position.

## Later
- Spawn any aircraft, pilot mistakes on cue, save points, lesson files, session reports and grading.
- Not covered: CRC practice, and ground or tower training (S1 and S2).

## Checks
- First, test `v0.15.6-test2` with two people. It still uses the home controller role for hosting.
- Each step gets automated tests. Steps 5 to 8 also need a real session with two or more people.
- The Linode role change goes live with the next installer, since it stops `test2` hosting.

## Open questions
- Who hears a transmission: only people on that TCP, like a real frequency (my pick), or the whole session?
- Keep the older ZJX files too (`zjx58`, `zjxeast` and so on)? I assumed yes.
- Should practice approaches include holds and procedure turns at first? I assumed they come after the basics work.
- For step 10, which panel limits matter to you (number of lines, one call at a time, and so on), and do you have screenshots of the layouts you want?
- Students won't have most of Launch Control after step 2. Should they still get the scenario brief option there (my pick), or always see the brief?
