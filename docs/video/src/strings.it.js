// The Italian film: see strings.en.js for what each part is.
window.STRINGS = {
  duration: 30.5,
  poster: 12.5,
  timing: [[0, 0], [3.2, 4], [9.6, 9], [13.9, 15], [14.6, 15.2], [19.1, 21], [24.6, 26], [28.2, 29.5], [30.1, 29.55], [30.5, 30]],
  narration: "voice/narration.it.mp3",
  captions: [
    { from: 0.1, to: 3.1, lines: ["I dischi si rompono,", "e le aziende cambiano idea."] },
    { from: 3.2, to: 9.6, lines: ["I tuoi file sono cifrati sul tuo dispositivo,", "e solo le tue dodici parole possono aprirli."] },
    { from: 9.7, to: 13.9, lines: ["Ogni file è diviso in pezzi,", "distribuiti sui server di altri membri."] },
    { from: 14.0, to: 19.1, lines: ["Quando alcuni di quei server spariscono,", "i pezzi rimasti bastano a recuperare tutto."] },
    { from: 19.2, to: 24.7, lines: ["Condividi un po' di disco, ricevi in cambio spazio per il backup,", "e la rete si ripara da sola."] },
  ],
  labels: {
    you: "tu",
    words: "le tue dodici parole",
    members: "altri membri",
    yours: "il tuo server",
  },
  end: {
    name: "RedundaNet",
    tagline: "Backup cifrato gestito dalla comunità. Open source.",
    address: "redundanet.com",
  },
  voice: "I dischi si rompono, e le aziende cambiano idea. Con Redunda Net, i tuoi file sono cifrati sul tuo dispositivo, e solo le tue dodici parole possono aprirli. Ogni file è diviso in pezzi, distribuiti sui server di altri membri: così, quando alcuni di quei server spariscono, i pezzi rimasti bastano a recuperare tutto. Condividi un po' di disco, ricevi in cambio spazio per il backup, e la rete si ripara da sola. Redunda Net. Gestito dalla comunità, e open source.",
};
