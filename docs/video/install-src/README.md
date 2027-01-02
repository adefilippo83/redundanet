# The "How to install" films

Three films of the install page are made from the files here, each in English and in Italian. Nothing in this folder is loaded by the site.

- `../how-to-install.mp4` follows the page's first path, a computer and a Linux server.
- `../how-to-install-pi.mp4` follows the second, a computer and a Raspberry Pi, which has one step more.
- `../how-to-install-alone.mp4` follows the third, a server with no other device. Who has a Raspberry Pi and nothing else is sent to the second film for the card and the disk.

- `film.js` draws any moment of the film on a canvas: the film is one function of time, so the video comes out the same every time it is made. It draws all three films; what differs is under `PI` and `ALONE`.
- `strings.en.js` and `strings.it.js` are of the first film, `strings.pi.en.js` and `strings.pi.it.js` of the second, `strings.alone.en.js` and `strings.alone.it.js` of the third. They hold every word on screen, the text the voice reads, and the timing. `cues` says at which second of the recording the voice says what the film shows, and `holds` where the film adds a short silence. The film, the sound and the captions all follow these. No version is named anywhere, so a release does not make a film old.
- `voice/` has the narrations, generated with ElevenLabs from the `voice` text of each language. In the text the name is written "Redunda Net", for the pronunciation.
- `shots/` are real screens in each language: the agent's page from its preview with sample data (the recovery phrase there is "alpha bravo charlie ...", not a real one) and the join form of `docs/join.html`. `boxes.js` holds where the buttons the film points at are. GitHub's page is drawn in `film.js`, with the words the form fills in. So are GitHub's page of a release and Raspberry Pi Imager, whose words are those of its own buttons in each language. `form-pi*` and `paired-pi` are the screens that name the storage node, with the name the image gives a Raspberry Pi.
- The terminal text in `film.js` is some of the lines that `install.sh`, `node install`, `node init`, `status` and `backup add` print, not all of them. The member key in the link is made up. Those of the Raspberry Pi are from `rpi-image/firstboot.sh` and the `disk` command of `agent/deploy/node/install.sh`, and were not recorded on a Pi; the disk in `lsblk` is made up.

## Making the videos again

Needs Node 22 or later, Chrome and ffmpeg. Nothing to install.

```bash
cd docs/video/install-src
./build.sh       # ../how-to-install.mp4, ../how-to-install.en.vtt and ../install-poster.jpg
./build.sh it    # the same in Italian
./build.sh en pi # ../how-to-install-pi.mp4, ../how-to-install-pi.en.vtt and ../install-pi-poster.jpg
./build.sh it pi # the same in Italian
./build.sh en alone # ../how-to-install-alone.mp4, ../how-to-install-alone.en.vtt and ../install-alone-poster.jpg
./build.sh it alone # the same in Italian
```

`FILM_LANG=it node render.mjs stills 30 76` draws single moments into `stills-it/`, to look at before a build; with `FILM=pi` too, of the second film into `stills-pi-it/`, and with `FILM=alone` of the third into `stills-alone-it/`.

## Taking the screens again

When the agent's page or the join form changes, the screens change with it:

```bash
(cd agent && go test -c -o /tmp/api.test ./internal/api)
cd docs/video/install-src
API_TEST=/tmp/api.test node capture.mjs en
API_TEST=/tmp/api.test node capture.mjs it
```

The capture uses the ports 4481 to 4485, and takes the version off the page. The numbers of the network on the page are in the states `waiting`, `joined` and `settled` of `agent/internal/api/preview_test.go`.

## Another language

Copy the strings file, translate it, record its `voice` text, set `recording`, `cues`, `holds` and each caption's `at` to the recording (`ffmpeg -i voice/narration.it.mp3 -af silencedetect=noise=-35dB:d=0.25 -f null -` finds the pauses), take the screens and build. The install page shows a language's own film once the language is in `data-film-langs` of that film's `<video>`; the others get the English one.
