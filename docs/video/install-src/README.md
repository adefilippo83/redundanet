# The "How to install" film

`../how-to-install.mp4` on the install page is made from the files here, and `../how-to-install.it.mp4` in Italian. Nothing in this folder is loaded by the site. The film follows the page's first path, a computer and a Linux server, step by step.

- `film.js` draws any moment of the film on a canvas: the film is one function of time, so the video comes out the same every time it is made.
- `strings.en.js` and `strings.it.js` hold every word on screen, the text the voice reads, and the timing. `cues` says at which second of the recording the voice says what the film shows, and `holds` where the film adds a short silence. The film, the sound and the captions all follow these two.
- `voice/` has the narrations, generated with ElevenLabs from the `voice` text of each language. In the text the name is written "Redunda Net", for the pronunciation.
- `shots/` are real screens in each language: the agent's page from its preview with sample data (the recovery phrase there is "alpha bravo charlie ...", not a real one) and the join form of `docs/join.html`. `boxes.js` holds where the buttons the film points at are. GitHub's page is drawn in `film.js`, with the words the form fills in.
- The terminal text in `film.js` is some of the lines that `install.sh` and `node install` print, not all of them.

## Making the videos again

Needs Node 22 or later, Chrome and ffmpeg. Nothing to install.

```bash
cd docs/video/install-src
./build.sh       # ../how-to-install.mp4, ../how-to-install.en.vtt and ../install-poster.jpg
./build.sh it    # the same in Italian
```

`FILM_LANG=it node render.mjs stills 30 76` draws single moments into `stills-it/`, to look at before a build.

## Taking the screens again

When the agent's page or the join form changes, the screens change with it:

```bash
(cd agent && go test -c -o /tmp/api.test ./internal/api)
cd docs/video/install-src
API_TEST=/tmp/api.test node capture.mjs en
API_TEST=/tmp/api.test node capture.mjs it
```

The capture uses the ports 4481 to 4484, and shows the newest version of `releases/index.yaml`. The version the terminals show is `version` in the strings. The numbers of the network on the page are in the states `waiting`, `joined` and `settled` of `agent/internal/api/preview_test.go`.

## Another language

Copy the strings file, translate it, record its `voice` text, set `recording`, `cues`, `holds` and each caption's `at` to the recording (`ffmpeg -i voice/narration.it.mp3 -af silencedetect=noise=-35dB:d=0.25 -f null -` finds the pauses), take the screens and build. The install page shows a language's own film once the language is in `data-film-langs` of its `<video>`; the others get the English one.
