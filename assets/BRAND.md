# Superman icon set

A neon cross-platform automation mark: two connected mobile platforms around a glowing test check, on a midnight digital field. The cyan, violet and lime accents represent device connectivity, execution and a passing test.

The current master artwork is `icon/superman-tech-master.png`, generated from the approved high-tech concept. The desktop client embeds selected derived files through `assets.go`.

## Source SVGs (`svg/`)

| File | Use |
| --- | --- |
| `superman-icon-1024.svg` | Full-bleed master, opaque, no corner mask. Source for store art, iOS-style exports and Icon Composer layers. |
| `superman-macos-1024.svg` | macOS app icon: 824 px rounded square (continuous corners) on a 1024 canvas, transparent margin, soft shadow. |
| `superman-windows-256.svg` | Windows app icon, 256 canvas. |
| `superman-linux-128.svg` | Linux app icon (hicolor `scalable`), with a darker bottom edge for depth. |
| `superman-android-foreground.svg`, `superman-android-background.svg` | Android adaptive icon layers (108 dp canvas; the character stays inside the 66 dp safe circle). |
| `superman-32.svg`, `superman-16.svg` | Redrawn on the pixel grid for favicons, tray icons and small sizes. The client's sidebar shows `superman-32.svg`. |
| `superman-menubar-template.svg` | macOS menu bar template image, 18 × 18 pt, black and alpha only (the system tints it). |

## Exports

| File | Contents |
| --- | --- |
| `icon/Superman.icns` | macOS app icon, 16 to 1024 px (@1x and @2x), built with `iconutil`; `mygo build` uses it (`macos.icon`). |
| `icon/superman-macos-1024.png` | The macOS icon at 1024 px, the PNG `mygo build` turns into the Windows and Linux icons. |
| `icon/superman-ios-1024.png` | The iPhone helper's icon: `svg/superman-icon-1024.svg` at 1024 px, full bleed and opaque (iOS masks the corners). Superman embeds it on macOS (`assets.IOSIcon`) and compiles it with `actool` into the WebDriverAgent helper it builds, which then shows as Superman Helper with this icon. |
| `icon/superman.ico` | Windows icon: 16, 24, 32, 48, 64, 128, 256 px. The 16 and 32 px frames are the redrawn versions. |
| `icon/hicolor/` | `<size>/apps/superman.png` for 16 to 512 px, plus `scalable/apps/superman.svg`, for Linux icon themes. The 32 px one is the tray icon on Windows and Linux. |
| `tray/supermanTemplate.png`, `supermanTemplate@2x.png`, `supermanTemplate.svg` | macOS status item image. The `Template` suffix makes AppKit treat it as a template image. |

All platform PNGs are resized from `icon/superman-tech-master.png` for visual parity. The full app SVGs embed the corresponding size-specific raster derivative; the Android and menu-bar SVGs remain purpose-built layer/template assets.

## Palette

| Role | Value |
| --- | --- |
| Field (dominant) | `#071A3A` to `#190B42`, with a midnight-blue digital glow |
| Connectivity | electric cyan `#14E7FF` and violet `#704BFF` |
| Test state | lime `#B9FF4D` for the passing check |
| Device surfaces | graphite `#0B1224` to `#1C2F5A`, with white highlights |
| Depth | restrained cyan/violet edge light and a subtle grid |

How the client uses these colors, and how it keeps them apart from the amber of "Needs you" and the red of "Stop", is in `docs/notes/client.md`.

## README images (`readme/`)

| File | Contents |
| --- | --- |
| `readme/hero.png` | Superman's window (1760 × 1100) during a real Claude Code run on an Android 16 emulator: the Send tap waits for approval. On the lemon field. |
| `readme/demo.gif` | The same run, about 12 s: the reply is typed, the Send waits, it is allowed and sent. |
| `readme/social-preview.png` | The repository's social preview (1280 × 640). GitHub reads it only from Settings › General › Social preview, so upload it there. |

They were made from captures of the e2e build taken through MyGo's automation socket, with the launch materials' scripts (kept outside the repository).
