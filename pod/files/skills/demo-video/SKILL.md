---
name: demo-video
description: Make a short narrated video that shows how something works, such as a feature of this platform, the person's app, a workflow or an idea, and give it to them as an MP4. Use when someone asks to see, show or explain something in a video, a demo, a walkthrough or a screen recording.
---

# Demo video

You write one page, `film.html`: the screens of the thing, drawn plainly, and
the steps, each with one spoken line and what happens on the screen. The kit
beside this file times it, says it, draws it and checks it, in a job, because
the chat has no browser and no voice. `KIT` below is the `kit` folder beside
this file, by its full path. Do not install anything, and do not record or
draw a video another way.

## 1. Learn how it really works

Before you write, find out what a person sees and does, and what happens
then, from what you can read: the platform's guide and documentation, the
app itself and its code, the workflow's folder, the job. Note the real names
of pages, buttons and states. Show only what you found. If a part is an idea
that does not exist yet, the title line says so. If you cannot find out how
it works, ask, and make nothing up.

Pick one concrete case that a stranger follows: one person who wants one
thing, from the start to what they have at the end. People are Alice, Bob and
Carol, and data is invented, never anyone's real names, messages or numbers.

## 2. Write the film

Make the folder `videos/<short-name>` in the folder you work in, and in it
`film.html`. This is a whole film:

```html
<!doctype html>
<meta charset="utf-8">
<link rel="stylesheet" href="/kit/film.css">
<script src="/kit/film.js"></script>

<section class="view" id="ask" data-who="Alice" data-place="Holidays app">
  <h1>New request</h1>
  <div class="card col">
    <div class="input" id="when">Which days?</div>
    <div class="row"><span class="btn main end" id="send">Send</span></div>
  </div>
  <div class="card" id="sent"><h2>Bob is asked</h2></div>
</section>

<section class="view" id="bob" data-who="Bob" data-place="Holidays app">
  <h1>Requests</h1>
  <div class="card row" id="open">
    <h2>Alice, 3 to 7 August</h2>
    <span class="btn main end quiet" id="yes">Agree</span>
  </div>
  <div class="card row" id="done">
    <h2>Alice, 3 to 7 August</h2>
    <span class="chip good end">Agreed</span>
  </div>
</section>

<script>
film({
  title: { name: 'Holidays', line: 'Ask for days off', say: 'How to ask for days off.' },
  why: 'Bob plans the team, so he has to agree.',
  steps: [
    { view: 'ask', say: 'Alice wants a week off in August.', do: [['type', 'when', '3 to 7 August'], ['click', 'send']] },
    { say: 'Bob plans the team, so he has to agree.', do: [['show', 'sent'], ['mark', 'sent']] },
    { view: 'bob', say: 'He sees that nobody else is away, and agrees.', do: [['click', 'yes'], ['swap', 'open', 'done']] },
  ],
})
</script>
```

- A **view** is one screen: `data-who` is the person whose it is and
  `data-place` the page or app they are in. Each time the film moves to another
  person or page, use another view: the film then shows the way there, with
  everyone in it at the top and a frame that goes to the next one. A view has
  something on it when it opens. A step without `view` stays where the last
  one was.
- **After a press**, swap the whole card for what the thing shows then. The
  buttons that were pressed are gone if they go in the real thing.
- **`why`** is the reason something is private or needs someone's yes, in the
  same words as the line that says it. Every film with such a thing says why.
  When nothing in it is, write `why: false`.
- **`do`** happens in order: `show`, `hide`, `click` and `mark` (a frame
  around it) take an id; `swap` puts the second id in the place of the first;
  `type` types into an `.input`; `text` changes an element's words. What is
  shown or swapped in later is hidden until then by itself.
- **Times are not yours to set.** New text stays for half a second and 0.3 s a
  word, a button or a mark for a second, and at most 0.4 s longer to keep pace
  with the voice. A text seen before in the film is not new. The kit refuses a
  film with a pause: a line that goes on after everything was read (say less,
  split it, or let more happen while it speaks), or more than 10 new words at
  once (show them in parts, or take words out).
- `film.css` has `.card`, `.row` (`.end` goes right), `.col`, `.split` (two
  columns), `.said` and `.said.me` (chat messages), `.input`, `.btn`
  (`.main`), `.chip` (`.good`, `.bad`), `.soft`, `.bottom` and `hr`. Add a
  `<style>` for what the thing itself looks like. The picture is 1600 by 900,
  and text is never smaller than 25 px.
- Give the class `quiet` to what is only scenery, such as a button that is
  not used: no time is kept for reading it. Never give it to text that the
  viewer needs, to get past the check.
- The look has no brand. Set `brand: {name: '...'}` for the name of the app
  or platform shown: a platform feature gets the name people know this
  platform by, which `javo-api /api/branding` gives as `name` (up to a `|`).
  Only when they gave you a logo, copy it into the folder and set
  `brand: {name, logo: 'logo.png'}`. `accent: '#0a7d5a'` sets the colour, and
  `theme: 'dark'` a dark screen. Nothing is loaded from the internet.

What makes it good:

- About 30 to 45 seconds, never over 60, 4 to 7 steps, one idea to a step.
- A line says what the screen cannot: why, who, what happens out of sight. It
  does not read the screen aloud, and has no greeting, praise or filler. Write
  it as one speaks, 6 to 16 words, with numbers and short forms spelled as
  they are said.
- Little text on the screen, in the thing's own words, and the same thing
  under the same name on every screen.
- The last step shows what the person has at the end.
- The voice speaks English only. For another language, or when they want no
  voice, leave every `say` out; the film then keeps time by reading, so put
  the needed words on the screen.

## 3. Make a draft and look at it

```sh
node KIT/job.mjs videos/<short-name> draft
```

It waits for the job and prints when each step happens, what to fix, and the
pictures it left in `videos/<short-name>/out`. It takes under a minute, now
and then some minutes. Give the command 30 minutes, and run one at a time.

Fix what it lists. Then open every `out/draft-*.jpg` with your read tool and
check each picture: is it true, can everything be read, does nothing overlap
or run out of its box, is what the line says to be seen, does the next step
follow, are pressed buttons gone, does the film say why? Fix and draft again until yes.

## 4. Make the video, look at it, give it

```sh
node KIT/job.mjs videos/<short-name> final
```

This leaves `out/<short-name>.mp4` (1920x1080, H.264 with sound), checked
for its length, its size and a voice that can be heard, and pictures taken
from that file. Look at every `out/final-*.jpg` before you give it to anyone.

Then give it, by its path in the home folder, and only the MP4:

- "Make me a video", "show me": `send_files`. It goes to them, under your
  answer.
- "Show the channel", "post it for everyone": `post_in_channel` with the MP4 in
  `files`, a sentence on what it shows as `text`, and `place` as they asked.
  They see it on a card first, and it is posted only when they press Post. Say
  that it waits for them, and never that it is posted.
- Where you do not have these tools, say its path.

Your answer is one or two sentences: what the video shows, how long it is, and anything in it that
does not exist yet.

If a job cannot start or fails and its reason is not in your film, say so in
a sentence and stop.

While you work, say what you are doing in plain words, such as "Reading how
approvals work", "Writing the scenes", "Recording the voice and making a
draft", "Checking the pictures" and "Making the video", never file names, commands,
or what is installed for it and the space that takes.

## Where the kit comes from

Adapted from the stage-show-demo skill (MIT, `kit/LICENSE`). The font is Fira
Sans (`kit/fonts/OFL.txt`). The voice is Pocket TTS by Kyutai with its
voice "jane", from the VCTK corpus, both CC BY 4.0. Do not use it to pretend
to be a real person.
