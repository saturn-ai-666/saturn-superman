# Superman icon set

A neon cross-platform automation mark: two connected mobile platforms around a glowing test check, on a midnight digital field. The cyan, violet and lime accents represent device connectivity, execution and a passing test.

Status: high-tech Superman artwork approved. The canonical raster master is `../assets/icon/superman-tech-master.png`.

## Source SVGs

| File | Use |
| --- | --- |
| `superman-icon-1024.svg` | Full-bleed master, opaque, no corner mask. Source for store art, iOS-style exports and Icon Composer layers. |
| `superman-macos-1024.svg` | macOS app icon: 824 px rounded square (continuous corners) on a 1024 canvas, transparent margin, soft shadow. |
| `superman-windows-256.svg` | Windows app icon, 256 canvas. |
| `superman-linux-128.svg` | Linux app icon (hicolor `scalable`), with a darker bottom edge for depth. |
| `superman-android-foreground.svg`, `superman-android-background.svg` | Android adaptive icon layers (108 dp canvas; the character stays inside the 66 dp safe circle). Import with Android Studio's Image Asset tool. |
| `superman-32.svg`, `superman-16.svg` | Redrawn on the pixel grid for favicons, tray icons and small Windows and Linux sizes. |
| `superman-menubar-template.svg` | macOS menu bar template image, 18 x 18 pt, black and alpha only (the system tints it). |
| `superman-preview.png` | Everything above at real sizes on light and dark backgrounds. |

## Exports (`export/`)

| File | Contents |
| --- | --- |
| `Superman.icns`, `Superman.iconset/` | macOS app icon, 16 to 1024 px (@1x and @2x), built with `iconutil`. |
| `superman.ico` | Windows icon: 16, 24, 32, 48, 64, 128, 256 px. The 16 and 32 px frames are the redrawn versions. |
| `favicon.ico`, `apple-touch-icon.png` | Web: 16 + 32 px favicon; 180 px opaque touch icon. |
| `linux/hicolor/` | `<size>/apps/superman.png` for 16 to 512 px, plus `scalable/apps/superman.svg`. Copy into `/usr/share/icons/hicolor` (or the app's own icon theme dir). |
| `menubar/supermanTemplate.png`, `supermanTemplate@2x.png`, `supermanTemplate.svg` | macOS status item image. The `Template` suffix makes AppKit treat it as a template image. |

All platform PNGs are resized from `../assets/icon/superman-tech-master.png` for visual parity. The full app SVGs embed corresponding size-specific raster derivatives; the Android and menu-bar SVGs remain purpose-built layer/template assets.

## Palette

| Role | Value |
| --- | --- |
| Field (dominant) | `#071A3A` to `#190B42`, with a midnight-blue digital glow |
| Connectivity | electric cyan `#14E7FF` and violet `#704BFF` |
| Test state | lime `#B9FF4D` for the passing check |
| Device surfaces | graphite `#0B1224` to `#1C2F5A`, with white highlights |
| Depth | restrained cyan/violet edge light and a subtle grid |

## Construction notes

- The master artwork is raster so every packaged platform icon shows the same approved concept; SVG deliverables embed the same master for visual parity.
- Android adaptive layers keep the phones and test mark inside the launcher safe area and use a monochrome outline for themed icons.
- Small sizes keep the neon palette but simplify to phone outlines, circuit traces and the checkmark so the mark remains legible.
- The menu bar template remains black-only and alpha-only so macOS can tint it.

## Explorations

`explorations/` keeps the palette rounds that led here (8 fields, 6 pinks on lemon, 5 oranges with a yellow ring), as comparison PNGs and per-option macOS SVGs.
