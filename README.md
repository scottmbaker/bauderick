# Bauderick

A serial terminal for Windows, made for people who build and debug hardware.
It shows sixel graphics, keeps the control lines and error counts in view, and
can be scripted in Starlark, a dialect of Python.

![Bauderick showing its demo session, with a sixel test image](docs/screenshot.png)

## Features

- **Connections:** COM ports at any baud rate, raw TCP and Telnet, several at once
  in tabs. The rate can be changed while connected, and an unplugged USB adapter
  reconnects when it returns.
- **Terminal:** xterm, VT340, VT220, VT102, VT100, VT52 and ANSI emulation, with
  UTF-8, CP437 or Latin-1 text, sixel images, and scrollback that rewraps when the
  window is resized.
- **Control lines:** CTS, DSR, DCD and RI indicators; DTR, RTS and BREAK buttons;
  timed pulses and boot-loader reset sequences; byte, framing, parity and overrun
  counts.
- **Hex view:** everything sent and received, in two colours, with timestamps.
- **Sending:** text with escapes, hex bytes, files with character and line delays,
  a send bar with history, and macros on Ctrl+Shift+F1 to F12.
- **File transfer:** XMODEM (checksum, CRC and 1K), YMODEM and ZMODEM. The
  character delay applies here too, for devices that cannot keep up.
- **Logging:** raw, text as the screen showed it, or a timestamped hex dump.
- **Sessions:** settings saved by name, as many as you like for the same port.
- **Find** and **keyword highlighting**, with regular expressions.

## Status

Bauderick is young. It has been used on real ports at 115200 baud with two CP/M
systems: typing, sustained output, sixel images drawn as they arrive, baud
changes, break, and XMODEM in both directions all worked. These have been tested
only in simulation so far:

- RTS/CTS, DSR/DTR and XON/XOFF flow control
- the DSR, DCD and RI indicators, and the line error counts
- reconnecting after an adapter is unplugged
- YMODEM and ZMODEM with other programs
- keyboard layouts other than US

Reports from real hardware are welcome, above all about these.

## Building

You need [Go](https://go.dev/dl/) 1.25.5 or later, and no C compiler. In PowerShell:

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-H windowsgui -s -w" -o bauderick.exe ./cmd/bauderick
```

The result is a single file with nothing to install. The program is for Windows;
on Linux only the packages without a user interface build.

## Getting started

To look around without any hardware, open the built-in demo device:

```
bauderick.exe -demo
```

For a real port, choose **File > New Session**, pick the port and its settings, and
press OK. **File > Save Session** keeps them under a name.

With `-profile NAME` the program opens a saved session and connects, and with
`-script FILE` it runs a script there. [docs/command-line.md](docs/command-line.md)
describes all options.

Shortcuts use Ctrl+Shift where they can, so that plain Ctrl keys reach the device:
copy is Ctrl+Shift+C and paste is Ctrl+Shift+V. **Help > Keyboard Shortcuts** lists
them all.

**If your board resets when you connect,** clear "Raise DTR" and "Raise RTS" on the
Serial Port page of the session options. The driver may still move the lines for an
instant as the port opens.

**ZMODEM downloads start by themselves** when the device offers a file. They go to
the last transfer folder and never overwrite anything. Session options can turn
this off.

## Scripts

A script drives the session in the current tab:

```python
term.send_line("help")
reply = term.expect("demo>", timeout=5)
if reply == None:
    fail("no prompt")
print(reply.before)
```

Run one with **Script > Run Script**, or try single lines in **Script > Script
Console**. From a batch file, `-exit` closes the program when the script has ended,
with an exit code of 0 only if it succeeded:

```
bauderick.exe -profile Board -script test.star -exit > result.txt
```

[docs/scripting.md](docs/scripting.md) describes the language and every function, as
does **Help > Script Reference** in short. [examples](examples) has scripts to start
from, such as finding a baud rate, logging in after boot, and a PASS/FAIL production
test.

Scripts have no access to files or the network, except that they can send and
receive files over the session.

## Development

```powershell
$env:BAUDERICK_NO_SERIAL = "1"
go test ./...
```

The tests need no hardware. While `BAUDERICK_NO_SERIAL` is set the program refuses
to open any serial port, which is also wise when automating it.

The version is the one line in [VERSION](VERSION); the build puts it in the About
box. The design, and what is known to be missing, is in
[PLAN-SERTERM.md](PLAN-SERTERM.md), named after the program's working title.

## Author

Scott Baker

## License

Copyright 2026 Scott Baker. Bauderick is licensed under the
[Apache License 2.0](LICENSE).

It uses [starlark-go](https://github.com/google/starlark-go) and
[golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys). Their licenses are in
[THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt). Include that file and
[LICENSE](LICENSE) when you pass the program on.
