---
name: show-me-guide
description: >-
  Build a feature guide as an ordered set of frames. Each frame shows a real
  command, config, trace, screenshot, or short clip, then one sentence about
  what the reader can do after seeing it. After the frame is on screen, look
  at it: the evidence must teach a new fact, and the frame must answer the
  so-what. Use when replacing slogan cards, adding a carousel, a training
  sequence, or a feature video, or when judging whether a frame captures
  attention.
---

# Show-me guide

**Moral:** A frame that only names a feature is not a frame. The reader sees evidence, then one sentence about what they can do. Looking at the source is not looking at the frame. A frame whose evidence repeats that sentence does not capture attention.

## Core constraints

**CONSTRAINT:** The skill text MUST NOT name a host product, brand, or private layout path. Host frames live in the host site or host docs.

- Enforcement: grep this file for a product name or a host-only path before shipping.
- Violation: STOP, delete the name from the skill, put the frame in the host.

CORRECT:

```text
Evidence: the host's documented base URL.
So-what: the reader calls that URL from every app.
```

PROHIBITED:

```text
This frame is for ProductA's private deploy path.
```

**CONSTRAINT:** A published frame MUST include evidence and one so-what sentence. Evidence is a command, a config excerpt, a trace excerpt, a screenshot of the running product, or a short clip of that same screen. The so-what sentence says what the reader can do after seeing that evidence.

- Enforcement: the published frame has an evidence field and a one-sentence so-what field.
- Violation: STOP, add the missing field or drop the frame.

CORRECT:

```text
Evidence: `tool secret set API_KEY`
So-what: The apps never hold that key.
```

PROHIBITED:

```text
Title: Keys stay safe.
Body: The platform uses a secure store.
```

**CONSTRAINT:** Before writing a frame, complete this gate in working memory. MUST NOT write the frame until the decision is PUBLISH.

```text
Candidate: [frame title]
Evidence quote from the product (command, config, trace, or capture path): YES: [quote] / NO
So-what is one sentence the reader can act on: YES: [sentence] / NO
Decision: PUBLISH | DROP
If PUBLISH: evidence: [the quote]
            so-what: [the sentence]
```

- Enforcement: every published frame has a completed gate whose Decision is PUBLISH and whose YES lines quote the evidence and the sentence.
- Violation: STOP, delete the frame that has no gate.

CORRECT:

```text
Candidate: One address
Evidence quote: YES: `curl https://gateway.example/v1/chat/completions`
So-what is one sentence: YES: The apps keep that URL when the model changes.
Decision: PUBLISH
```

PROHIBITED:

```text
For each feature, decide whether it needs a picture.
Only include frames that feel concrete.
```

**CONSTRAINT:** When a frame is shown on a page, in a carousel, as an image, or as a clip, MUST open that rendering and look at it before calling the frame done. MUST NOT treat a fetched page, a diff, or the source file as having looked.

- Enforcement: the done gate quotes what is on the screen.
- Violation: STOP, open the rendering, look, then run the gate again.

CORRECT:

```text
Looked at the rendered frame: YES: a trace row named "tool call failed", then the sentence "You can see where the run failed."
```

PROHIBITED:

```text
The page returned 200, so the frame is done.
```

**CONSTRAINT:** After looking, complete this gate in working memory. MUST NOT call the frame done until the decision is KEEP. Capture attention means the evidence teaches a fact the reader did not already have: it is new, they can learn it, and it is a reason to look. MUST NOT score attention by color, size, or contrast. The right message means the screen answers the so-what.

```text
Candidate: [frame title]
Looked at the rendered frame: YES: [what is on the screen] / NO
New fact the so-what sentence does not already say: YES: [fact from the evidence] / NO
So-what answered on the screen: YES: [the sentence on the screen] / NO
Decision: KEEP | REDO
If KEEP: new fact: [the fact]
         so-what: [the sentence]
```

KEEP only when every line is YES. If Looked is NO, Decision is REDO. If New fact is NO, the frame does not capture attention: Decision is REDO. If So-what is NO, the frame does not send the right message: Decision is REDO.

- Enforcement: every frame called done has a KEEP gate, the new-fact quote is not in the so-what sentence, and the so-what quote is the sentence on the screen.
- Violation: STOP, redo the frame or drop it.

CORRECT:

```text
Candidate: Where it broke
Looked at the rendered frame: YES: a trace row named "tool call failed", then "You can see where the run failed."
New fact the so-what sentence does not already say: YES: the failed row is the tool call
So-what answered on the screen: YES: You can see where the run failed.
Decision: KEEP
```

PROHIBITED:

```text
Candidate: Your devices
Looked at the rendered frame: YES: the base URL, then "Your devices share that address."
New fact the so-what sentence does not already say: NO
So-what answered on the screen: YES: Your devices share that address.
Decision: KEEP
```

**CONSTRAINT:** A screenshot or clip MUST be a capture of the running product or of its real config. MUST NOT draw a fake screen, and MUST NOT use a stock illustration as the evidence.

- Enforcement: the image or clip path is a capture, or the frame uses a command, config, or trace excerpt instead.
- Violation: STOP, replace the fake screen with a real excerpt or drop the frame.

CORRECT:

```text
evidence: site/static/guide/trace.webp
capture: Phoenix page for one failed call
```

PROHIBITED:

```text
evidence: a drawn mock of a dashboard
```

**CONSTRAINT:** Published frames in one guide MUST use different jobs. The next frame MUST be the next job, not a second wording of the same claim.

- Enforcement: the so-what sentences in one guide are not the same claim.
- Violation: STOP, merge the duplicates into one frame.

CORRECT:

```text
Frame 1 so-what: The apps keep one URL.
Frame 2 so-what: A failed call leaves a dump you can read.
```

PROHIBITED:

```text
Frame 1 so-what: The apps keep one URL.
Frame 2 so-what: Clients call a single address.
```

## Checklist

- [ ] **No host name in the skill:** this file names no product
      Method: grep the skill for a product or private path
      Pass: none
      Fail: STOP, move the name to the host
- [ ] **Every frame gated:** each published frame has a PUBLISH gate with a quoted YES
      Method: count frames against gates
      Pass: equal counts, every Decision is PUBLISH
      Fail: STOP, drop the ungated frame
- [ ] **Evidence is real:** command, config, trace, capture, or clip
      Method: open the evidence
      Pass: it exists in the product or the docs
      Fail: STOP, drop the frame
- [ ] **One so-what:** one sentence, a different job from the frame before it
      Method: read the so-what lines in order
      Pass: one sentence each, no repeated claim
      Fail: STOP, cut or merge
- [ ] **Looked at the rendering:** the done gate quotes the screen
      Method: read the Looked line
      Pass: YES quotes what is on the screen
      Fail: STOP, open the rendering and look
- [ ] **Attention:** the evidence teaches a fact the so-what does not say
      Method: the new-fact quote is absent from the so-what sentence
      Pass: New fact is YES and Decision is KEEP
      Fail: STOP, redo the frame
- [ ] **Right message:** the screen answers the so-what
      Method: the so-what quote is the sentence on the screen
      Pass: So-what is YES and Decision is KEEP
      Fail: STOP, redo the frame
