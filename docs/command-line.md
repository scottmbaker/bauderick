# Command line

```
bauderick.exe [-demo] [-profile NAME] [-config DIR] [-script FILE [-exit]]
```

| Option | Meaning |
|---|---|
| `-demo` | open a session with the built-in demo device |
| `-profile NAME` | open the saved session NAME and connect |
| `-config DIR` | keep settings and saved sessions in DIR instead of `%APPDATA%\bauderick` |
| `-script FILE` | run a script when the session has connected |
| `-exit` | close the program when the script has ended |

`--profile` and `-profile=NAME` work too. Put a name or path with blanks in quotes:
`-profile "Lab supply"`. A wrong command line shows the list of options, as does `-h`.

Without options the program offers the saved sessions, or a new one if none is saved.
**Help > Command Line** shows the options in the program.

## Combinations

- `-demo` and `-profile` together open two tabs. A script then runs in the one of
  `-profile`.
- `-script` needs `-profile` or `-demo`.
- `-exit` needs `-script`.
- `-config` goes with all others. If DIR has no saved sessions yet, `-profile` finds none
  there.

## Running a script

A relative FILE starts at the current folder. In the script itself, relative paths of
`send_file` and `receive_file` start at the folder of the script.

The script starts once the session has connected and runs as if started with
**Script > Run Script**: its output is in the script console, and **Script > Stop
Script** stops it. If the session cannot connect, the script does not run, and the
console says why. The first attempt counts; the program does not try again.

Without `-exit` the window stays open afterwards.

With `-exit` the program can run unattended:

- The window appears as usual, and closes when the script has ended or cannot run. What
  the script sent last still goes out first. If flow control holds it up for 30
  seconds, that counts as a failure.
- No message boxes and no questions appear. Messages go to standard error.
- Settings are not saved, neither those of the program nor those of the session, such as a
  baud rate that the script has set.
- Closing the window or the tab stops the script, without a question.
- There is no time limit. A script that waits with `timeout=None`, or loops without end,
  keeps the program open.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | with `-exit`: the script ran to its end without an error |
| 1 | with `-exit`: the script failed, was stopped or could not be read, its last data could not be sent, or the session did not connect |
| 2 | the command line is wrong; nothing was opened |

Without `-exit` the code is 0 when the window closes, whatever became of the script. It is
1 if the program could not start.

A script fails if an error ends it. Use `fail("reason")` when a test has not passed: a
script that only prints "FAIL" has succeeded as far as the exit code is concerned.

## Output

If standard output is a file or a pipe, everything that the script of `-script` prints goes
there as well as to the console. If standard error is a file or a pipe, the reason of a
failure goes there: the error message of the script with its line, or why it did not run.
The two are independent.

- The text is UTF-8, each `print` ending in LF.
- Notes made with `term.log` and what the device sends are not included.
- Only the script of `-script` is copied, not what is run from the menu later.
- Without a redirection nothing is written, also not to a console window that the program
  was started from.
- Output that cannot be written, as on a full disk, is lost without an error.
- With standard error redirected, a wrong command line is reported there instead of in a
  message box.

## Examples

A batch file waits for the program and gets its exit code:

```bat
@echo off
bauderick.exe -profile Board -script test.star -exit > result.txt 2> problem.txt
if errorlevel 1 (
    echo FAIL
    type problem.txt
    exit /b 1
)
echo PASS
```

At the prompt of `cmd`, a window program is not waited for unless `start` is used:

```bat
start /wait bauderick.exe -profile Board -script test.star -exit
echo %errorlevel%
```

PowerShell waits if the output goes into a pipe, or with `Start-Process`:

```powershell
.\bauderick.exe -profile Board -script test.star -exit | Tee-Object result.txt
$LASTEXITCODE

$p = Start-Process .\bauderick.exe "-profile Board -script test.star -exit" -Wait -PassThru
$p.ExitCode
```

To try a script without hardware, and without touching your own settings:

```
bauderick.exe -demo -config C:\temp\bauderick -script test.star
```

When you automate the program on a machine with real ports, set the environment variable
`BAUDERICK_NO_SERIAL` to anything while you try things out: it then refuses to open any
serial port.
