# Images in the transcript

The research and decisions of ledger item 169, closed 2026-12-12 and released in v1.21.0 ([LEDGER.md](../ledger/LEDGER.md#done)).

Researched at 1eaf9e79 (`feat/compaction-strategy`) on 2026-12-12. Codex at rust-v0.177.3 (commit 58a34cde); its image files did not change from rust-v0.176.0 (131c5624), where #66189 shipped. The composer's thumbnails and the places images show were read at rust-v0.177.1 (68bee04c) by a helper agent, and checked here at `transcript_view/layout.rs:508-540` and `transcript_image/composer.rs`. Paths below are under `codex-rs/tui/src/`. iTerm2 at v3.6.9 (c30dfc51, 2026-03-10) and its nightlies to 2026-12-11.

## Summary

The owner asked for "the image visualization Codex now seems to be doing when you paste an image". In Codex that is a strip of 6×3-cell thumbnails of the pasted images, above the draft in the composer. uah now draws that strip, and also shows your sent images under your messages in the transcript, which Codex does not do (Decision 2).

Codex draws images with the kitty graphics protocol, or with sixel where kitty's protocol is missing. It finds the terminal from its environment and gets the cell's size from the window size ioctl. Each frame, it places the visible part of each image as a cropped image at the cursor, and deletes and redraws an image when that part changes. uah's line renderer scrolls rows with scroll regions and erases rows before it writes them, so it builds on the part of the protocol that Codex uses only inside tmux: virtual placements drawn with Unicode placeholder cells. The image is sent once. Its cells are text that the renderer moves, clips and erases like any other text. Kitty, Ghostty and iTerm2 3.6 and later draw these cells. Every other terminal, and tmux, keeps today's `[Image #N]` text.

## What Codex does

**Protocols.** There are three: `ImageProtocol::{Kitty, KittyLocalFile, Sixel}` (`terminal_capabilities/images.rs:24-29`).

- Kitty sends PNG bytes directly in 4096-byte chunks: `a=T,t=d,f=100,c=…,r=…,q=2,i=…,m=…,C=1` (`pets/image_protocol.rs:114-142`).
- KittyLocalFile sends a temporary PNG file's path (`t=f`, `:144-159`). Codex uses it for iTerm2.
- Sixel goes through Codex's own encoder (`pets/sixel.rs`).

There is no halfblock fallback and no iTerm2 OSC 1337.

**Detection.** Codex reads the environment (`terminal_capabilities/images.rs:82-171`). It sends a kitty graphics query only for `TERM_PROGRAM=herdr` outside a multiplexer (`terminal_capabilities.rs:168-171`):

1. tmux turns it off (`:83`), unless Codex runs fullscreen with `allow-passthrough`. Zellij turns it off too (`:87`).
2. `KITTY_WINDOW_ID` and WezTerm's variables select Kitty (`:116-121`).
3. iTerm2 3.6 or later selects KittyLocalFile, and older iTerm2 gets "upgrade required" (`:21`, `:161-167`).
4. kitty, ghostty or wezterm in `TERM` or `TERM_PROGRAM` selects Kitty (`:186-196`).
5. Windows Terminal, foot, mlterm, or `sixel` in `TERM` selects Sixel (`:198-203`).

**Size.**

- **The cell's size** comes from the window size ioctl (`crossterm::terminal::window_size`), as pixels divided by cells. Codex rejects a cell over 65,536 pixels (`tui/image_cells.rs:6-21`), and assumes 8×16 when there is no report (`transcript_image.rs:123-124`).
- **An inline image** is at most 768 pixels wide when its ratio is 2:1 or more, 480 for any other landscape image, and 400 for the rest. It is at most 400 pixels high, or 6 rows in fullscreen tmux. It is never wider than the columns available (`transcript_image.rs:148-161`).
- **The cells.** The pixels are padded with transparency to whole cells, because kitty stretches an image to the cells it is placed in (`:282-295`). The cells are columns = ⌈w/cell⌉ and rows = ⌈h/cell⌉.

**The composer's thumbnails** (`transcript_image/composer.rs`, at rust-v0.177.1). Codex shows them inline and fullscreen, wherever it has a protocol:

- Each image attached to the draft shows as a tile of 6×3 cells (`:26-28`, "square with typical 8 × 16 pixel cells"), one cell apart. The tiles are in the order the draft names them (`:112-125`).
- The strip sits inside the composer's block, above the draft, with a blank row between (`height`, `:77-88`; `bottom_pane/chat_composer/composer_layout.rs:178-185`).
- Tiles that do not fit are counted: "+N" (`:161-163`, `visible_thumbnails` at `:220-230`).
- A tile not loaded yet shows its `[Image #N]` label (`:153-158`).
- The tile is the image fitted inside a one-pixel edge, on the message background. The edge is the background blended 45% toward white or black (`make_tile`, `:180-215`). A tile larger than 384×160 pixels is drawn at a fraction of that size (`tile_size`, `:168-178`).
- In inline mode the tiles are erased before history rows go into the scrollback (`tui.rs:1588-1601`).

**Where images show in the transcript.** Only in the fullscreen transcript (`display.fullscreen_transcript`, the alternate screen, Rich mode):

- `view_image` results and generated images (`image_path`, `transcript_view/layout.rs:508-534`);
- local images in the agent's Markdown, whose labels are swapped for previews (`AgentMarkdownCell`, `layout.rs:535-540`, `transcript_view/text_images.rs:34-75`).

Your sent message shows its `[Image #N]` text only: no preview is drawn in a user message's cell. #66189 passes the transcript view's placements to the ctrl+t pager. Outside Dot rooms, nothing turns them on there (the helper's reading; not checked here). Codex asks only for the images in view (`request_visible_images`, `transcript_view.rs:536`), and loads them in the background (#65079).

**Redraws.** After each frame, Codex compares the image placements with the frame before (`custom_terminal.rs:405-540`):

- An image that left is deleted with `a=d,d=I` (`:462-471`, `pets/image_protocol.rs:60-62`).
- An image with the same pixels that only moved gets `a=d,d=i` and a new `a=p` (`:96-102`, `custom_terminal.rs:517`).
- Any other image is cropped to its visible rows and sent again at the cursor (`transcript_image.rs:210-277`).

Inside tmux, the virtual placement writes U+10EEEE cells. Only the first cell of a row gets a row diacritic, and the cells after it inherit (`pets/image_protocol.rs:79-91`). iTerm2 "does not retain image data" (`terminal_capabilities/images.rs:10-12`), which is why Codex sends iTerm2 a file and resends every frame.

**Settings.** Pets have a protocol choice (`auto`, `kitty`, `sixel`; `pets/image_protocol.rs:30-58`). Transcript images have no setting and no feature flag (searched `features/src/lib.rs` and the config for `transcript_images`, `inline_images`, `show_images`).

## Current state

Before this item, at 1eaf9e79:

- `bubble` and `render` draw the transcript as lines, and `term/screen.go` writes only the rows that changed. It erases each row before writing it, and moves rows with DECSTBM scroll regions (`term/screen.go:115-187`, `:364-430`).
- uah left Bubble Tea after 1.8.4 for its own terminal layer (`internal/tui/README.md`, "The terminal layer"), so the lead's note about Bubble Tea v2's cell renderer applies to `term.Screen` instead.
- A message keeps its image tags in `Item.Raw` (`state/reduce.go:132`, `state/runevents.go:54`), and its text shows `[Image #N]`.
- `charmbracelet/x/ansi` v0.11.8, already a dependency, has the kitty encoder (`ansi/kitty`: options, chunking, `Placeholder`, `Diacritic`) and an iTerm2 package.

## What must be done

Done on the branch (see Branch, checks, and reviews below), with this design:

0. **The composer's thumbnails, as Codex's.** Each image attached to the draft (`State.Attached`) whose label the draft still has shows above the draft. It is a tile of 6×3 cells, in the draft's order, one cell apart, with "+N" for those that do not fit and a band row before the draft (`render/thumbs.go`). A tile is an image of its own, made of the same placeholder cells as the transcript's previews (item 1), with its own ID (`state/thumbs.go`). It is asked for ahead of the transcript's images, and deleted once the draft no longer has its image, as after a send.
   - The tile is the image fitted inside a one-pixel edge (`images.Store.Thumbnail`). Codex fills it with the message background; uah leaves it clear, so the band shows through whatever the theme, and the edge is a see-through grey.
   - Until the terminal has a tile, the tile shows its label, as Codex's.
   - uah draws the full screen on the alternate screen, with no scrollback to write into, so Codex's erase before history rows go into the scrollback has no counterpart.
1. **Kitty Unicode placeholders, in every supported terminal.** An image is sent once (`a=T,f=100,U=1,C=1,c,r,q=2`, chunked, through `kitty.EncodeGraphics`) as a virtual placement. Each image row in the transcript is then `U+10EEEE` plus a row and a column diacritic per cell, in the foreground colour `38;2;R;G;B`, which carries the image's 24-bit ID.
   - **Every cell carries both diacritics.** A cut by the window edge, the pill, a toast or the peek overlay then never leaves a cell that relies on the cell before it.
   - **The rows are ordinary lines.** The screen's scroll, span and erase logic needs no change. A partly visible image shows its visible cells, and nothing is redrawn on a scroll.
   - **Clearing the screen keeps the placements.** The renderer's full redraw after a resize clears the screen with ED 2, and kitty's clear filters skip virtual placements (`kitty/graphics.c:2978-2993` at kitty 68a45646; ED at `kitty/screen.c:5751-5759`). Ghostty's clear deletes only visible, non-virtual placements (`src/terminal/kitty/graphics_storage.zig:1370-1390`, `:1611-1628` at ghostty 90c60853). Positional deletes in iTerm2 skip them too (`KittyImageController.swift:108-111` at v3.6.9).
2. **Which terminals.** The environment decides, as in Codex (`term/graphics.go`, `placeholdersFor`):
   - kitty (`TERM` with kitty, or `KITTY_WINDOW_ID`);
   - Ghostty (`TERM` xterm-ghostty, or `TERM_PROGRAM` ghostty);
   - iTerm2 3.6 or later (`TERM_PROGRAM_VERSION`, or `LC_TERMINAL` and `LC_TERMINAL_VERSION` over ssh).

   The true colour profile is required, because a downsampled colour, or no colour with `NO_COLOR`, names another image. Images are off inside tmux, screen and zellij. A `TERM_PROGRAM` that names another terminal wins over inherited kitty variables.
3. **iTerm2 draws placeholders from 3.6.0.**
   - The Metal renderer has `kittyImageRuns` at v3.6.0, v3.6.4 and v3.6.9 (`sources/Metal/iTermMetalDriver.m`). `KittyImageRenderer.swift:105-140` at v3.6.9 draws "unicode placeholder runs".
   - The December 2026 nightlies fix details: diacritics read by position (8f2c8bbe), and stacking and missing placements (85c707f0). Neither applies to cells with explicit row and column diacritics and a 24-bit ID.
   - Codex's own iTerm2 path never uses placeholders (it uses cursor placements with files), so this needs the owner's look.
   - **Codex says iTerm2 does not retain image data** (`terminal_capabilities/images.rs:9-12`: "Some implementations discard pixel data when the placement is removed"). uah never removes a placement it still shows: it sends an image again in place of the old placement, and deletes it only when no message has it. At v3.6.9 iTerm2 keeps transmitted images in a 320 MB LRU (`KittyImageController.swift:246`). Its `clear()` (`:311-318`) drops every image, and the code that calls it was not checked. If iTerm2 calls it on the alt screen switch or on ED 2, images vanish after a resize there. See Decision 9.
   - **Direct, chunked transmission.** uah sends `t=d` with `m=1` chunks. iTerm2 parses both (`KittyImageCommand.swift:43`, `KittyImageController.swift:397-484`). Codex sends iTerm2 a temporary file (`t=f`) instead; no reason is given beside retention.
4. **The cell's size** comes from `TIOCGWINSZ`, as in Codex. When there is no report, the default is 8×16. Each side is capped at 1,024 pixels and the cell at 65,536 pixels. The size is read again on every SIGWINCH, including one that keeps the grid (a font size change), and a change places the images again.
5. **Size.** Codex's inline budget (`images.Cells`), at most the window's width less 4 cells. The preview is scaled with CatmullRom and padded to whole cells (`images.Store.Preview`).
6. **Where.** Under your message's text, inside its band, one band row before and after each image. The text keeps `[Image #N]`.
7. **Lifecycle.**
   - **Who does what.** `state` gives each image in a message an ID and asks for it (`EffShowImage`); `noteImages` runs from `put` and `update`, like `noteLinks`. `bubble` reads, scales and encodes the image off the update loop and returns `term.PutImage`. `term` writes the bytes between frames, then hands the model `state.ImageShown`, so a frame never draws cells before the image is there.
   - **One image at a time.** `state` asks for the next image only after the answer for the one before. A send for an older width therefore never lands after one for a newer width. A refit while an image is sent queues that image again behind the rest.
   - **Images that leave.** A new or switched session, `/clear`, and going back before a message, forget the images no message has now. `term.DropImages` deletes them from the terminal and from the set it sends again after an editor. An image whose message left while it was sent is deleted when its answer comes.
   - **ctrl+g and the other editors.** The image went with the alt screen, so `term` sends every image again after it takes the terminal back.
   - **Leaving.** `term` deletes every image it sent (`a=d,d=I`) on every exit path, as part of the restore sequence.
   - **A width change** asks for every image again. The shell sends again only those whose cells, or the cell's pixels, change: the preview is padded to whole cells.
8. **Passes that restyle lines.** Going back's fade, the selection, the search's matches and the copy leave image rows alone: their colour is the image's ID, and their cells are not text. An image row is told by its start (the indent, the ID's colour, a cell of the first column), so text that holds U+10EEEE is still text.
9. **The render cache.** A message's cached lines name image IDs. When images are forgotten (`Graphics.Gen`), every cached message is drawn again, so one drawn before with an ID that is gone shows the new one.

### Branch, checks, and reviews

Built on `ledger/169-inline-images` from `feat/compaction-strategy` at 1eaf9e79; merged and released in v1.21.0.

- **Checks** at the last fix: `go test -race ./...` passes except `TestWrapSeatbeltNetwork`, which fails on the base too. `golangci-lint run ./...` and `GOOS=linux golangci-lint run ./...` report 0 issues, and `memoria check` is OK. One full `-race` run, with a Codex review running at the same time, timed out `TestLoopSetsMouseAndTitleAndRestoresThem` (a 5-second wait). It passed 30 of 30 alone under `-race`, and in the next full run.
- **Reviews:** `codex review --base feat/compaction-strategy` with gpt-6.3-astra at medium.
  - **Round 1** found 4, all fixed:
    - a send for an older width could land last, so images now go one at a time;
    - forgotten images stayed in memory and were sent again after an editor, so `forgetImages` and `DropImages` were added;
    - a copy that started on an image row lost the text after it;
    - a font size change that kept the grid was missed.
  - **Round 2** found 3, all fixed:
    - `/clear` kept its images;
    - a new cell size with the same cells was not sent again;
    - the message selected to go back to lost its image.
  - **Round 3** found 2, both fixed:
    - a cached message could name a forgotten ID after a session was loaded again;
    - text with U+10EEEE was taken for an image row.
  - **Round 8** (the 1 for a later commit, the last) found 3, all fixed, with no review after them:
    - images that failed to write again after `Exec` were taken as shown; they now go with the next frame, before its cells, and that frame is retried as any failed frame is;
    - an agent's view took the session's whole graphics, so its messages could show an image the session sent, with cells a refit did not redraw there; it now takes the thumbnails only (`Graphics.Thumbs`);
    - `PutImage` without a failure message kept an image whose write failed; it no longer does.
    - Each of the three has a test that fails without its fix, as do a deleted label dropping its thumbnail before a send (`TestTUI_ThumbnailLeavesWithItsLabel`) and a tile that failed to write staying text (`TestTUI_ThumbnailThatFailsToWrite`).
  - **Round 7** (the last of the lead's 2 more) found 2:
    - fixed: a failed image write was taken as shown. Rounds 4 and 5 skipped this, on the belief that a failed write ends the program. That was wrong: a failed frame is drawn again, and the program ends only when writes keep failing (`TestFrameWriteErrors`). `term.PutImageOr` now hands the model `ImageNotShown`, and the image is not kept;
    - left Open (Decision 11): an image sent from an agent's view (ctrl+o) shows no preview there, since that view reduces the agent's events into a state of its own and drops their effects.
  - **Round 6** found 2, both fixed:
    - the strip could push an approval's details off a short screen, so it now hides while an approval or the questions show (as Codex drops its strip when the rows are short). This replaces round 5's change to the panel's room;
    - a thumbnail that failed was not asked for again when the image was pasted again.
  - **The lead's review of 1eafa247** found 1, fixed: a retry after a failed refit kept the image's old cells, so it counted as shown before the answer, and at the old size was never sent again.
  - **Round 5**, on the composer's thumbnails, which the lead asked for after round 4, found 3:
    - fixed: an agent's view (ctrl+o) drew no thumbnails, since it draws the agent's state; it now takes the session's draft images;
    - fixed: the questions' panel was sized without the strip's rows. The test (`TestThumbnailsLeaveTheQuestionsRoom`) holds the invariant, but it passed before the change too, so the change is defensive;
    - skipped again: a failed image write, for the reason in round 4.
  - **Round 4** (the one more round for the round 3 fixes) found 3:
    - fixed: an image that could not be sent stayed out after it was pasted again;
    - fixed: the pty test kept inherited `STY`, `ZELLIJ` and iTerm2 variables, which turn images off;
    - skipped: a failed write of an image still reports it shown. A write to the terminal fails only when the terminal is gone, and then the next frame's write fails too and the program ends, so there is nothing to fall back to.

## Decisions for the owner

All are Open, with the default taken.

1. **Where the image goes.** Codex swaps a label for its preview inside the text. Default: under the message text, which leaves the text and its wrapping unchanged.
2. **Which images in the transcript.** Codex shows `view_image` results, generated images and the Markdown's local images, and not your sent images. Default: your sent images only, under your message, beyond what Codex does. The owner's ask was the pasted image, so this is uah's own choice. `view_image` and Markdown images are left for later. To match Codex exactly, turn off the transcript previews and keep the thumbnails.
3. **Terminals without placeholders.** WezTerm, foot, Windows Terminal and Konsole would need Codex's per-frame crop and redraw, or sixel. Default: text only. WezTerm lacks placeholders as far as checked; not verified.
4. **tmux.** Placeholders are text, so tmux moves them with the pane. The transmission still needs `allow-passthrough on` and DCS wrapping, as in Codex's fullscreen tmux mode. Default: off, as the owner expects.
5. **When images are sent.** Default: every image in the transcript as soon as it appears, including a resumed session's images. Codex sends only the images in view. A session with many large images sends them all once at start.
6. **A setting to turn images off.** Codex has none for transcript images. Default: none, so rule 8 does not apply.
7. **Detection.** Default: the environment only, as Codex does. A kitty graphics query (`a=q`) would also find terminals behind ssh without `TERM_PROGRAM`, at the cost of an answer to wait for.
8. **Faded views.** Going back and searching fade the text but leave images in full colour. Fading them needs the image sent again with lowered alpha. Default: left as they are.
9. **iTerm2.** Default: on from 3.6, with placeholders and direct transmission, as kitty and Ghostty get. Not checked by eye: whether iTerm2 keeps the image after an editor, a resize, or a clear. If it does not, the fallback is Codex's path (a temporary file, placed at the cursor each frame), or text only in iTerm2.
10. **Cell size without a pixel report.** Some terminals leave the ioctl's pixel fields at 0 (behind some ssh setups). Default: 8×16, as Codex. A `CSI 16 t` query would give the real size, at the cost of an answer to wait for.
11. **Images in an agent's view.** The thumbnails show there, since the composer is the session's. An agent's transcript shows `[Image #N]` only: its view reduces the agent's events into its own state and drops their effects. Default: text, as before this item. Showing them needs that view's effects run, or its images noted in the session's state.

## Verification

- **term** (`graphics_test.go`, `screen_graphics_vt_test.go`):
  - the detection table;
  - `GraphicsMsg` after the first size;
  - an image written between frames before its message;
  - nothing written to a terminal without images;
  - deletes on leave, before the alt screen goes;
  - deletes before ctrl+g's editor and the last sequence of each image sent again after it, before the redraw;
  - dropped images deleted once, and not sent again after an editor;
  - in a real pty (`TestPtyCellSize`), the cell's size from the ioctl, and again after a pixel change that keeps the grid;
  - uah's frames with an image, streamed and scrolled through `Screen` into the x/vt emulator, every cell checked in all optimization variants, and the placeholder cells checked after each frame.
- **images** (`preview_test.go`): the sizes, the padding, the thumbnail's tile (its size per cell, edge, and centred image), and the refusal of references outside the store.
- **thumbnails** (`state/thumbs_test.go`, `render/thumbs_test.go`, `bubble/graphics_test.go`):
  - a thumbnail per attached image, asked for one at a time, its own ID beside the transcript's;
  - dropped on send;
  - the strip: three tile rows and a band row above the draft, in the draft's order, a label for a tile not shown yet, "+1" at 20 cells, and nothing without graphics;
  - through the shell: ctrl+v sending a 6×3 tile first, shown four rows above the draft, and deleted after the send;
  - the strip in an agent's view, the strip hidden while the questions show, and a failed thumbnail asked for again on a new paste.
- **state** (`graphics_test.go`):
  - IDs given once per image, from a random base, within 24 bits and never 0;
  - history noted before the report;
  - versions raised on `ImageShown`, and not again for the same cells;
  - one image asked for at a time;
  - refits and cell changes, and a refit while an image is sent;
  - images forgotten and deleted when their messages leave (going back, another session, `/clear`), also one being sent;
  - an image that could not be sent, asked for again when a new message attaches it.
- **render** (`graphics_test.go`):
  - the exact escape sequences and the band layout;
  - nothing without graphics or before the image is shown;
  - a cut to the window;
  - search and selection leaving image rows;
  - a copy that leaves them out, and a copy that starts on an image row;
  - the image kept on the message selected to go back to;
  - a cached message drawn again with an image's new ID;
  - text with U+10EEEE copied as text;
  - a chip, `ansi.Cut` and `TruncateLeft` that keep whole cells.
- **bubble** (`graphics_test.go`), through the real embedded engine and fakellm, with a fake terminal that reports graphics or not:
  - ctrl+v, then send;
  - one chunked, quiet transmission sized 48×15 for 1280×800 at 10×20 cells;
  - placeholder rows in the view;
  - a narrower window placing the image again at 36×12, and a new cell size with the same cells sending it again;
  - none without graphics;
  - a resumed session's image sent from its history;
  - `/new` deleting the old session's image.
- **Manual.** The pixels cannot be seen in a test. Build the branch (`go build -o uah-169 ./cmd/uah` in the worktree), then in kitty, Ghostty, and iTerm2 3.6 or later, and once inside tmux, with your own home (a reply needs the login):
  1. Run `./uah-169` in a scratch folder, copy a screenshot, and press ctrl+v. Check a small tile of it shows above the prompt; paste two more and narrow the window to see "+N".
  2. Type a question and press enter. Check the tile goes and the image shows under the message.
  3. Scroll it half off the top with the wheel; the visible half shows.
  4. Resize the window narrower; the image shrinks.
  5. Press ctrl+g, quit the editor, and check the image is back.
  6. Change the font size (cmd+plus); the image is placed again for the new cell.
  7. Quit, and check `./uah-169 resume --last` shows the image again.
  8. Inside tmux the message shows only `[Image #1]`.

## Size and risk

M. Risks:

- terminals that report kitty or Ghostty but draw placeholders differently;
- iTerm2 placeholder bugs in 3.6.x releases;
- a burst of transmissions when a session with many images resumes.

## Sources

- Codex at rust-v0.177.3:
  - `terminal_capabilities/images.rs`;
  - `pets/image_protocol.rs`;
  - `transcript_image.rs`;
  - `tui/image_cells.rs`;
  - `custom_terminal.rs`;
  - `transcript_view.rs`;
  - `transcript_view/text_images.rs`, `image_requests.rs`;
  - `features/src/lib.rs`;
  - PRs #66122 (01bc072f, pasting several copied images) and #66189 (7d6f0470, pager placements);
  - the history of `transcript_image.rs` (#61919, #63801, #64254, #65079, #66037, #66189, #66293).
- iTerm2: `sources/KittyImageCommand.swift`, `KittyImageController.swift` and `KittyImageRenderer.swift` at v3.6.9; `sources/Metal/iTermMetalDriver.m` at v3.6.0, v3.6.4 and v3.6.9; commits 8f2c8bbe and 85c707f0.
- Ghostty at 90c60853: `src/terminal/kitty/graphics_storage.zig`, `src/terminal/Terminal.zig` (`eraseDisplay`).
- kitty at 68a45646: `kitty/graphics.c` (the clear filters) and `kitty/screen.c` (ED, the alt screen); kitty's graphics protocol, Unicode placeholders section; `charmbracelet/x/ansi` v0.11.8 `kitty/`.
