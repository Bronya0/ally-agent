# Third-Party Notices

Ally is licensed under GPL-3.0-only. Third-party components and artwork retain their respective licenses.

## Native UI and Go dependencies

The native desktop uses `github.com/egoist/mygo v0.7.1`. Go module versions are recorded in `go.mod` and `go.sum`; dependency license texts and copyright notices remain in their module distributions. Agent dependencies continue to include `mvdan.cc/sh/v3` (BSD-3-Clause) and `github.com/go-git/go-git/v5` (Apache-2.0).

## Icons

The sidebar and GitHub SVG paths are extracted from the original frontend's `@vicons/antd 0.13.0`, which integrates Ant Design Icons under the MIT license. See `resources/icons/LICENSE`, `resources/icons/NOTICE.txt`, and `resources/icons/antd/NOTICE.txt`.

## Avatar artwork

Character images are preserved from the original Ally frontend. Each character's source, attribution, and license conditions remain in its directory under `resources/avatar/`. These include artwork with noncommercial and share-alike conditions. The per-character notices must accompany redistribution; the artwork is not relicensed by the application's GPL license. The `resources` package embeds the accompanying notices along with the images.

## ripgrep

Official ripgrep release archives are retained under `tools/ripgrep/`. Copyright (c) 2015 Andrew Gallant. Ripgrep is available under the MIT License or the Unlicense; both texts are retained in `third_party/ripgrep/`. See `tools/ripgrep/README.md` for archive provenance.

## fd

Copyright (c) 2017-present The fd developers. The official archives in `tools/fd/` are available under the MIT License or Apache License 2.0. Both license texts are included in `third_party/fd/`. See `tools/fd/README.md` for the release and checksums.

## Inter fonts and HTML preview charts

Inter weights 400/500/600/700 are preserved from the original frontend and converted from WOFF2 to TrueType for native font registration. Copyright 2016 The Inter Project Authors. Distributed under SIL Open Font License 1.1; see `resources/fonts/LICENSE.txt` and `resources/fonts/NOTICE.txt`.

The interactive HTML preview embeds Apache ECharts from the original frontend. Apache-2.0 license: `resources/preview/ECHARTS-LICENSE.txt`; the bundled JavaScript retains its own notices.

Mermaid diagram previews embed Mermaid 12.2.0 (MIT). License: `resources/preview/MERMAID-LICENSE.txt`; the bundled JavaScript retains dependency notices.

## Word layout preview

The offline Word layout preview bundles docx-preview 0.4.1 (Apache-2.0) and JSZip 3.10.2 (MIT option, with upstream dependency notices). See `resources/preview/DOCX-PREVIEW-LICENSE.txt` and `resources/preview/JSZIP-LICENSE.txt`. These assets are embedded; opening a document does not download a library or upload document contents.

## LAN address QR code

`github.com/skip2/go-qrcode` (MIT)

Copyright (c) 2014 Tom Harwood

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
