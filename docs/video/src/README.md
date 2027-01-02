# The "How it works" film

`../how-it-works.mp4` on the home page is made from the files here. Nothing in this folder is loaded by the site.

- `film.js` draws any moment of the film on a canvas: the film is one function of time, so the video comes out the same every time it is made. Open `index.html` in a browser to watch it live, or `index.html?t=12.5` for one moment.
- `strings.en.js` holds every word on screen, the text the voice reads, and the timing that makes the picture follow the recording. A translation is a copy of this file with its own recording: `strings.it.js` and `voice/narration.it.mp3` make `../how-it-works.it.mp4`. `index.html?lang=it` shows it.
- `voice/` has the narrations, generated with ElevenLabs from the `voice` text of each language. In the text the name is written "Redunda Net", for the pronunciation.
- `render.mjs` writes the frames with the Chrome installed on the machine; `build.sh` makes the video from them.

The film shows six pieces and six servers on purpose and never says how many of how many: the encoding of the live network changes, the film should not.

`../how-it-works-story.mp4` is the same film laid out tall, 1080 by 1920, for a phone story: `index.html?story` shows it, and its top and bottom are left clear for the app's own controls. No page of the site links to it; it is there to be downloaded.

## Making the video again

Needs Node 22 or later, Chrome and ffmpeg.

```bash
cd docs/video/src
./build.sh            # ../how-it-works.mp4 and ../poster.jpg
./build.sh it         # ../how-it-works.it.mp4 and ../poster.it.jpg
STORY=1 ./build.sh    # ../how-it-works-story.mp4
```

With a new recording, find its pauses (`ffmpeg -i voice/narration.it.mp3 -af silencedetect=noise=-35dB:d=0.18 -f null -`) and set `duration`, `timing` and the captions' times in the language's strings to them, and the times in `../how-it-works.it.vtt` too. `poster` is the second the still picture is taken at.

The home page shows a language's own film once the language is in `data-film-langs` of its `<video>`; the others get the English one.
