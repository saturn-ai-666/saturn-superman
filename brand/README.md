# Superman icon set

A simple Superman mark: a black S on a bright yellow field. Small tray and sidebar marks use a circular yellow field; square app icons use a full yellow field.

Status: yellow-and-black Superman mark approved. The canonical raster master is `../assets/icon/superman-tech-master.png`.

## Source SVGs

| File | Use |
| --- | --- |
| `superman-icon-1024.svg` | Full-bleed master, opaque, no corner mask. Source for store art, iOS-style exports and Icon Composer layers. |
| `superman-macos-1024.svg` | macOS app icon with a yellow square field and black S. |
| `superman-windows-256.svg` | Windows app icon, 256 canvas. |
| `superman-linux-128.svg` | Linux app icon (hicolor `scalable`). |
| `superman-android-foreground.svg`, `superman-android-background.svg` | Android adaptive icon layers (108 dp canvas; the character stays inside the 66 dp safe circle). Import with Android Studio's Image Asset tool. |
| `superman-32.svg`, `superman-16.svg` | Redrawn on the pixel grid for favicons, tray icons and small Windows and Linux sizes. |
| `superman-menubar-template.svg` | macOS menu bar image, 18 x 18 pt, circular yellow field and black S. |
| `superman-preview.png` | Everything above at real sizes on light and dark backgrounds. |

## Exports (`export/`)

| File | Contents |
| --- | --- |
| `Superman.icns`, `Superman.iconset/` | macOS app icon, 16 to 1024 px (@1x and @2x), built with `iconutil`. |
| `superman.ico` | Windows icon: 16, 24, 32, 48, 64, 128, 256 px. The 16 and 32 px frames are the redrawn versions. |
| `favicon.ico`, `apple-touch-icon.png` | Web: 16 + 32 px favicon; 180 px opaque touch icon. |
| `linux/hicolor/` | `<size>/apps/superman.png` for 16 to 512 px, plus `scalable/apps/superman.svg`. Copy into `/usr/share/icons/hicolor` (or the app's own icon theme dir). |
| `menubar/supermanTemplate.png`, `supermanTemplate@2x.png`, `supermanTemplate.svg` | macOS status item image. The `Template` suffix makes AppKit treat it as a template image. |

All platform PNGs use the same yellow-and-black S mark. Circular tray and sidebar assets keep transparent corners; square app assets use a full yellow field.

## Palette

| Role | Value |
| --- | --- |
| Background | `#FFD43B` |
| Mark | `#111111` |

## Construction notes

- The master artwork is raster so every packaged platform icon shows the same approved mark.
- Android adaptive layers use the same black S on yellow, with a black S monochrome layer for themed icons.
- Small sizes keep the neon palette but simplify to phone outlines, circuit traces and the checkmark so the mark remains legible.
- The menu bar template remains black-only and alpha-only so macOS can tint it.

## Explorations

`explorations/` keeps the palette rounds that led here (8 fields, 6 pinks on lemon, 5 oranges with a yellow ring), as comparison PNGs and per-option macOS SVGs.
