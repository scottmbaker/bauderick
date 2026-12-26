# Bauderick design notes

A serial terminal for Windows, written in Go, for programmers and hardware
developers. This file records the design, what has been verified and how, and
what is known to be missing.

The program was first developed under the working name "serterm"; this file keeps
that name.

## Decisions

| Topic | Decision | Why |
|---|---|---|
| Language | Go 1.25, **no cgo** | The build is `go build` and needs no C compiler. |
| GUI | Native Win32 through our own thin bindings (`internal/win`) | Real menus, common dialogs, tab control, status bar and system fonts. |
| Terminal drawing | Custom-drawn child window: GDI text into a 32-bit DIB back buffer | We own every pixel, so sixel is a blit rather than a toolkit feature. |
| Sixel | Decoded to BGRA, sliced into per-cell fragments stored in the screen grid | Images then scroll, erase, get overwritten and enter scrollback exactly like text. |
| Sessions | Tabs in one window; each tab owns a connection, emulator, capture buffer and log | Matches how several boards are worked at once. |
| Connections | COM port, raw TCP, Telnet, built-in demo/loopback | Network serial adapters and emulators use the same UI. |
| Profiles | One JSON file per profile in `%APPDATA%\bauderick\profiles` | Named, more profiles than ports, easy to copy or diff. |
| Scripting | Starlark (`go.starlark.net`), a Python dialect, with a `term` object for the session | A real language with loops, functions and data structures; sandboxed by default. |
| Linux | Every package except `internal/win` and `internal/gui` builds on Linux | A Linux front end can be added later without touching the core. |
| Automated tests | Demo device, sockets and pipes only; no test opens a COM port | The ports of a developer's machine are attached to real equipment. `BAUDERICK_NO_SERIAL` enforces it. |

## Layout

```
cmd/bauderick/      program entry
internal/appinfo/   product name and version
internal/term/      emulator: parser, screen, scrollback, sixel, charsets, key encoding
internal/serial/    COM port access and enumeration (Windows; Linux termios)
internal/conn/      connection interface: serial, tcp, telnet, demo
internal/session/   one connection and its emulator, send queue, capture, log, reconnect
internal/profile/   profile and application settings, JSON storage
internal/capture/   timestamped TX/RX capture ring, log writers
internal/xfer/      XMODEM, YMODEM, ZMODEM
internal/script/    script interpreter
internal/win/       Win32 bindings (windows only)
internal/gui/       application window, views, dialogs (windows only)
tools/mkres/        makes the .syso files that hold the manifest and icon
examples/           scripts to start from
docs/               reference of the command line and of scripting
```

The session layer is what the GUI, scripts and transfers all drive.

### Building and testing

Release build, from the repository root:

```
go build -trimpath -ldflags "-H windowsgui -s -w" -o bauderick.exe ./cmd/bauderick
```

with `CGO_ENABLED=0` and `GOTOOLCHAIN=local`. `go test ./...` needs no hardware.

While the environment variable `BAUDERICK_NO_SERIAL` is set to anything, the
program refuses to open any serial port ("serial ports are disabled by
BAUDERICK_NO_SERIAL"); listing them still works. The test suites that could reach
a port (`serial`, `conn`, `session`, `script`, `gui`) set it for themselves. Set it
as well when starting the program from a script or driving it automatically.

The GUI tests make the real window, hidden, and drive it with messages. Two
optional variables add to a test run:

* `BAUDERICK_SHOTS` names a folder; `TestShots` in `internal/gui` then saves a
  picture of every dialog and pane there, for a person to look at.
* `BAUDERICK_ZMODEM_TOOLS` names a folder that holds `rz` and `sz`; the
  `TestTools` tests in `internal/xfer` then transfer files with them over pipes.

### Emulator (`internal/term`)

* DEC-style state machine parser (ground, ESC, CSI, DCS, OSC, ignored strings).
* Emulations: ANSI (ANSI.SYS / BBS), VT52, VT100, VT102, VT220, VT340 (sixel), xterm.
  The choice sets the device-attribute replies, default character set and a few
  behaviours; sequences from the larger set are still accepted.
* Character sets: UTF-8, CP437, Latin-1; DEC special graphics through G0/G1.
* Screen: primary and alternate buffers, scroll region, origin mode, autowrap,
  insert mode, tab stops, SGR with 16/256/true colour, cursor styles, DECCOLM
  80/132, mouse reporting, bracketed paste, window title, OSC 52 clipboard.
* Sixel: colour registers (RGB and HLS), repeat, raster attributes, aspect ratio,
  transparent background (P2=1), scrolling and DECSDM display mode, private
  registers (mode 1070), `XTSMGRAPHICS` and `CSI 14/16/18 t` size reports. The
  images of a session may take 256 MB together (a profile setting); beyond that
  the oldest are dropped and leave blank cells.
* An image is shown while it is received, scrolling as it grows. The grid only
  changes when the image is complete, because the aspect ratio, the width or the
  background can still change; until then the methods that read the screen
  compute the lines with the image on them, when a view asks (`partial.go`).
  Every such line has an image of its own, one cell high, that never changes, so
  the view can draw it without the session lock. These lines and the decoder's
  buffer do not count towards the memory limit. They are limited by the largest
  image, 4096 x 4096 (64 MB each).
* Notes of the program and the local echo go through the same parser as what is
  received, so they are held while the device is in the middle of a sequence, a
  string or an image, and appear after it, in order. Up to 64 KB are held; beyond
  that the oldest are dropped. There is no time limit, because a device may pause
  anywhere. Disconnecting or Reset Terminal ends a sequence that never does
  so itself. A sequence begun by the local echo, as by the Esc key, is given up
  when the device sends something (`internal/session/local.go`).
* Display-only modes for debugging: show control codes as symbols instead of
  acting on them.

### Scripting (`internal/script`)

Scripts are Starlark. The dialect options that standard Starlark leaves off are
turned on so a script reads like a Python file: `while` loops, recursion, sets,
top-level `if`/`for`/`while`, and reassignment of globals. A script has no file,
network or system access of its own. It sees Starlark's built-ins, `math`, `json` and
`struct`, and our own functions:

* `term`: the session that the script runs against. It sends, waits for replies, drives
  and reads the control lines, changes the baud rate, connects and transfers files.
* `time`: the clock, elapsed time, pauses and formatting.
* `hex`, `unhex`, `crc16`, `crc32`, `checksum` and `help`.

`docs/scripting.md` describes them all. The table `entries` in `builtins.go` is the one
source of the functions, their signatures and their short descriptions; `help()` and
Help > Script Reference are made from it, and a test compares `docs/scripting.md` with it.

A run is cancellable from the UI (Script > Stop Script). It has no time limit, but
these limits keep a slip from using up the machine's memory:

* No single operation (`+`, `*`, `%`, `join`, `format`, `replace`, `str`, `sorted`
  and so on) may make a text of more than 64 MB or a list of more than 10 million
  items, or multiply integers to more than about 8 million bits. The size is worked
  out first, and the operation fails without being tried.
* Values nested more than 1000 levels deep cannot be turned into text or JSON, and
  JSON that deep, or longer than 8 MB, cannot be decoded.
* An integer of more than 100,000 digits cannot be turned into text, or read from
  text or JSON.
* A script that makes the program's memory grow by more than 512 MB is stopped. The
  script's own thread checks this as it runs, at most every 10 ms.

`print` goes to a script console pane. The pane also has a prompt for trying
things on a device by hand. Variables persist from one input to the next, and so
do the bytes that the device sent and no input has read yet (the last 1 MB), so
one input can send and the next read the reply. A script file begins with
nothing received.

File access is limited to `send_file` and `receive_file`; their paths resolve
against the script's folder.

### Scripts from the command line (`internal/gui/startup.go`)

`-script FILE` runs a script through the console of its tab, as the menu does, once the
session reports that it has connected. `-exit` closes the program afterwards with an exit
code; `docs/command-line.md` lists the codes. Such a run may have nobody watching, so:

* Message boxes are replaced by lines on standard error, and closing the window asks
  nothing.
* The settings are not saved. The run would otherwise leave its window place, an open
  console and its script in the user's own settings.
* The program waits up to 30 seconds for data that the script has queued, since closing
  the connection drops it.

What the script prints is copied to standard output, and errors to standard error, if these
are files or pipes. A window program has no console of its own, and the handles it gets in
one lead nowhere, so the type of the handle decides. The copy is made on the script's
goroutine, before the console leaves lines out.

### Hardware and programmer features

* Port list with friendly names, refreshed when devices arrive or leave.
* Signal bar always in view: CTS, DSR, DCD, RI as indicators; DTR, RTS and
  BREAK as clickable toggles; TX/RX activity; byte counts; framing, parity,
  overrun and break error counts.
* Hex view of the session (offset, hex, ASCII, TX and RX coloured, timestamps).
* Any baud rate, changeable without disconnecting. Hardware and software flow control.
* Auto-reconnect when a USB adapter is unplugged and returns.
* A note in the status bar, and a red TX light, when flow control or the device
  holds up sending, with the reason if it is known; Port > Discard Unsent Data.
* Send: text with escapes, raw hex bytes, files with per-character and per-line
  delays, break of chosen length, DTR/RTS pulse sequences for board reset, macros.
* Send line under the terminal with history and a choice of line ending.
* Newline translation for both directions, local echo, strip 8th bit.
* Logging: raw, text as the screen shows it (UTF-8, corrections applied), or hex
  with timestamps and direction.
* Scrollback, selection, copy and paste, find.
* X/Y/ZMODEM transfers, raw TCP and Telnet, scripts.

## Status

Everything listed above is implemented. This table says how each part has been
checked.

| Part | Checked by | Not yet checked |
|---|---|---|
| Emulator, sixel, reflow | unit tests and a fuzz test; a sixel image from a real device | |
| Serial port layer | its overlapped I/O (reads, writes, closing, discarding, loss of the far end) over a named pipe; two USB adapters, see below | flow control, DSR, DCD and RI, line errors, unplugging |
| Sessions, options, logging, send tools, macros, find, highlighting | GUI tests against the demo device | |
| Signal bar, hex view, counters | GUI tests against the demo device | real line errors |
| TCP and Telnet | tests against local servers, Telnet window size included | |
| X/Y/ZMODEM | all five protocols both ways through the GUI against our own implementation; Windows builds of `rz` and `sz` over pipes (the `TestTools` tests, not repeated since ZMODEM last changed); XMODEM both ways on hardware | a stock Linux `sz`/`rz` over a real line; YMODEM and ZMODEM on hardware |
| Scripting | unit tests; every script in `examples/`, and the examples in `docs/scripting.md` that suit it, run against the demo device | |
| Scripts from the command line | GUI tests against the demo device, with pipes for the output; the built program from a batch file and from PowerShell | a run against a real port |

### Verified on hardware

Except where noted, on 2026-12-23: 115200 8N1, no flow control, xterm emulation,
against a CP/M system on a three-wire link.

* Connecting, typing and receiving text. A 100-character burst was echoed back
  byte for byte.
* 25 open/close cycles with no pause between them: no failure and no false
  "in use". Each open took 21 ms and each close about 105 ms.
* The baud rate changed while open (9600, 57600, 230400, back to 115200); DTR
  and RTS stayed raised and the prompt answered afterwards.
* Sustained receive of 16,820 and 50,418 bytes of text at the sender's pace,
  about 9,100 bytes/s: every line present, no line errors counted.
* An 80 x 60 sixel image.
* A sixel image appearing while it arrives, from the ray tracer on the first
  CP/M system on 2026-12-24.
* RTS and DTR lowered and raised: no error, and the device was undisturbed.
* A 250 ms break, which the device saw.
* XMODEM receive of a 14,592-byte file from the CP/M system's own sender, as
  XMODEM (checksum), XMODEM-CRC and XMODEM-1K. Each took under 4 seconds with no
  retries, and the three files were identical. Repeated on 2026-12-24 with files
  of 1, 64, 110 and 114 blocks, again without retries.
* On a second CP/M system, on 2026-12-24 through a Prolific USB adapter at
  115200: XMODEM both ways at full speed, files of 1, 64 and 110 blocks, no
  retries, and the files read back identical. This link raises CTS, and the
  program sees it.
* XMODEM sending to a device that cannot keep up, on 2026-12-24. The first
  CP/M system's receiver loses bytes of a block that arrives without gaps at
  115200, so sending at full speed fails. With the session's character delay at
  1 ms, files of 1, 64 and 110 blocks went through without retries and read back
  identical; 14,005 bytes took 23 s. The receiver refuses 1 KB blocks.

### Not yet verified on hardware

* The DSR, DCD and RI indicators; neither link above lit them.
* RTS/CTS, DSR/DTR and XON/XOFF flow control, and the report that sending is held.
* Counting of real framing, parity and overrun errors.
* The exact timing of DTR, RTS and break, and the board reset sequences.
* Noticing that a USB adapter was unplugged, and reconnecting.
* YMODEM and ZMODEM.
* A real 150% DPI monitor (simulated only), the bell sound, and keyboard layouts
  other than US (AltGr, dead keys, IME).

### Trying a new adapter

A sensible order:

1. A spare adapter with a loopback plug (TX to RX, RTS to CTS, DTR to DSR): what is
   typed comes back, and CTS and DSR follow the RTS and DTR buttons.
2. Change the baud rate while it is open, and type again.
3. Toggle DTR and RTS, and pulse them.
4. Send a break.
5. Unplug the adapter and plug it in again: it reconnects by itself.
6. Then a real board.

| Symptom | Likely cause |
|---|---|
| The board resets on connecting | DTR/RTS at open: untick both "Raise" boxes on the Serial Port page |
| "... is in use by another program" | Another program, or another tab, has the port open |
| "... does not accept ..." | The driver refused the settings: rate, data bits, parity or stop bits |
| Garbage, and the FE (framing) count rises | Wrong baud rate |
| The PE (parity) count rises | Wrong parity or data bits |
| Receives but does not send, CTS dark, "Sending held: waiting for CTS" | RTS/CTS flow control without the wires for it |
| The OE (overrun) or OVF (overflow) count rises | Data comes faster than the PC takes it |
| Drops within seconds with the cable in | The status bar says why; please report the exact message |
| Cable pulled, but still "Connected" after about 5 seconds | That driver hides the removal; please report which adapter it is |
| Disconnect takes about 2 seconds | The driver is slow to cancel I/O |

### Behaviour worth knowing

* Application shortcuts use Ctrl+Shift (New Session Ctrl+Shift+N, Close Tab
  Ctrl+Shift+W, Copy/Paste Ctrl+Shift+C/V) so plain Ctrl keys reach the device.
  Ctrl+Tab, Ctrl+0, Ctrl+= and Ctrl+- are still taken by the application.
* XMODEM and YMODEM are refused when the port uses XON/XOFF; all transfers are
  refused below 8 data bits.
* ZMODEM auto-receive (per profile, on by default) starts without asking and
  saves to the last transfer folder; it never overwrites.
* The program never connects to anything but the demo device on start-up unless
  `-profile NAME` is given.
* DTR and RTS may glitch when a port opens: the driver sets them before the
  program can. For boards that reset on these lines, untick the two "Raise" boxes.
* A serial port that was lost is tried again until it is back. A network
  connection is made again only after an error, not when the host closed it.
* Closing a tab or the window asks once about sessions that are connected and
  about changed settings of saved sessions; both are one global option. A change
  of baud rate or zoom counts as a changed setting.
* In xterm emulation the numeric keypad always sends digits, as xterm does with
  NumLock on. The VT emulations send the DEC codes in application keypad mode.
* Telnet sends CR LF as it is and any other CR as CR NUL. A CR goes out at once;
  its NUL follows with the next byte or after 20 ms, so that an LF sent within
  that time still makes a CR LF.
* A text log gets a line when it is complete, so an unfinished one (a prompt) is
  not in the file until the line ends, the connection ends or logging stops.
* Hex input takes a single digit as a byte ("1 2 A"), but refuses a longer group
  with an odd number of digits. `\NNN` in macros and the Send dialog is octal.
* Damaged profile files are listed grey in Sessions. A damaged `settings.json` is
  kept as `settings.json.bad-<time>` and the user is told.
* Menu commands easily missed: Port > Baud Rate > Other..., Port > Discard Unsent
  Data, File > Rename Tab, Duplicate Tab and Close Other Tabs.
* The scrollback limit counts rows, so narrowing a nearly full history drops
  the oldest lines; the alternate screen is not reflowed.
* Bytes of a file transfer do not appear in the hex view or the log.
* The product name lives in `internal/appinfo`; after changing it, re-run
  `go run ./tools/mkres ./cmd/bauderick`.
* The version lives in the `VERSION` file in the root and nowhere else. It is
  embedded when the program is built, and Help > About shows it.

## Open items

* Known gaps of the emulation: double-width and double-height lines (DECDWL,
  DECDHL), the Heath H19 extensions to VT52, combining accents (dropped),
  protected characters (DECSCA), and left and right margins (DECLRMM).
* Other retro terminals (ADM-3A, Heath H19, TeleVideo) are candidates.
* A Linux front end is not planned; only the core is kept portable.
