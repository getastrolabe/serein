# Serein

Serein keeps the mirrors of a PlaneWave telescope slightly above the
temperature of the air: warm enough to stay free of dew, close enough not to
blur the images. It drives the Delta-T heaters, and the fans of the primary
mirror, through the HTTP server of PWI4.

Each mirror has its own PID loop. The window shows the temperatures of the last
24 hours, in English or French.

![Temperatures of the air, of both mirrors and of the backplate over 24 hours](docs/temperatures.png)

## Install

You need Windows 10 or 11 and PWI4, connected to the Delta-T. Download
[Serein-Setup.exe](https://github.com/getastrolabe/serein/releases/latest/download/Serein-Setup.exe)
and open it; it asks for no administrator rights. The program is not signed, so
Windows may warn you first.

1. In PWI4, switch its own heater regulation off: only one program may choose
   the power.
2. Open Serein. It only reads until you press **Regulate**.
3. Watch the first night. The default settings, 0.5 °C above the air, were
   tuned on one telescope; yours may need others.

## Good to know

- Close Serein before PWI4. Closing its window puts the heaters back to 0 %,
  and a closed PWI4 no longer takes that order.
- **The Delta-T keeps its last power when nothing drives it.** If PWI4 freezes
  or the computer goes down, only cutting the supply of the Delta-T stops it.
- The heaters also go to 0 % when the regulation crashes, or when readings are
  missing for a minute. A mirror stops when its order is not followed, when
  heating has no effect, or when its power is changed elsewhere, until you take
  back control.
- The fans start when the primary mirror is too warm. They stop once it has
  cooled and the air falls by less than 1.5 °C an hour. The mirror is not heated
  meanwhile, nor in the 5 minutes that follow.
- The air is the ambient probe of the Delta-T, the only one PWI4 publishes. The
  probe of the focuser can differ.
- The same page is at http://127.0.0.1:8231. Settings, log and one file of
  readings per day are in `%AppData%\serein`.

## Build

With Go; the installer also needs NSIS.

    make test        tests, on a simulated telescope
    make windows     build/serein.exe
    make installer   build/Serein-Setup.exe
    make resources   the icon and manifest, with mingw-w64
    go run ./cmd/serein -simulate 127.0.0.1:8220    a simulated PWI4

## Licence

Serein is an independent project, not affiliated with PlaneWave
Instruments. PlaneWave, Delta-T and PWI4 are names of their products. It comes
without any warranty: you remain responsible for your telescope.

MIT License

Copyright (c) 2026 Emmanuel Valentin

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## AI-Assisted Development

This project uses AI coding assistants as part of its development
workflow, including tools such as Claude Code and OpenAI Codex.

AI assistants may contribute to code implementation, refactoring,
testing, documentation and code analysis.

All AI-generated or AI-assisted contributions are reviewed and
validated by human maintainers before being merged.

Human maintainers remain responsible for the quality, security
and correctness of the codebase.
