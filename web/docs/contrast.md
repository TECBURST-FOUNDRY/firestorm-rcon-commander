# Contrast check

Measured with the vue-ui-design contrast tool (WCAG 2 ratio). L = light theme, D = dark theme, [ui] = 3:1 minimum for borders, dots and focus rings. Brand: logo orange `#f58a00` (primary, with dark text; its darker edge `#a34b00` carries the 3:1 outline on light) and Tiberium green (online, success, privacy on, selected chips: `#1a6b00` light, `#5ee21a` dark). All pairs pass.

```
L text
  #12161b on #ffffff  →  18.16:1  PASS (needs 4.5:1)
L muted on surface
  #48515c on #ffffff  →  8.06:1  PASS (needs 4.5:1)
L muted on surface-2
  #48515c on #edeff2  →  6.99:1  PASS (needs 4.5:1)
L muted on surface-3
  #48515c on #e2e5ea  →  6.38:1  PASS (needs 4.5:1)
[ui] L border-strong on surface
  #6b7480 on #ffffff  →  4.74:1  PASS (needs 3.0:1)
[ui] L border-strong on bg
  #6b7480 on #f4f5f7  →  4.34:1  PASS (needs 3.0:1)
L primary btn text on logo orange
  #1a0d03 on #f58a00  →  7.72:1  PASS (needs 4.5:1)
L primary btn text, hover
  #1a0d03 on #e07d00  →  6.44:1  PASS (needs 4.5:1)
[ui] L primary btn edge on surface
  #a34b00 on #ffffff  →  5.89:1  PASS (needs 3.0:1)
[ui] L primary btn edge on bg
  #a34b00 on #f4f5f7  →  5.40:1  PASS (needs 3.0:1)
L accent text on surface
  #8f4200 on #ffffff  →  7.13:1  PASS (needs 4.5:1)
L accent text on bg
  #8f4200 on #f4f5f7  →  6.53:1  PASS (needs 4.5:1)
L accent text on surface-2
  #8f4200 on #edeff2  →  6.19:1  PASS (needs 4.5:1)
L badge-accent
  #8f4200 on #ebddd1  →  5.36:1  PASS (needs 4.5:1)
[ui] L focus on bg
  #8f4200 on #f4f5f7  →  6.53:1  PASS (needs 3.0:1)
[ui] L focus on surface
  #8f4200 on #ffffff  →  7.13:1  PASS (needs 3.0:1)
L danger btn / text
  #b42318 on #ffffff  →  6.57:1  PASS (needs 4.5:1)
L green text (online, success) on surface
  #1a6b00 on #ffffff  →  6.67:1  PASS (needs 4.5:1)
L green text on bg
  #1a6b00 on #f4f5f7  →  6.12:1  PASS (needs 4.5:1)
L green text on surface-2
  #1a6b00 on #edeff2  →  5.79:1  PASS (needs 4.5:1)
L badge-ok
  #1a6b00 on #dae7d6  →  5.22:1  PASS (needs 4.5:1)
L privacy-on / selected chip text on green tint over bg
  #1a6b00 on #d1dfcf  →  4.82:1  PASS (needs 4.5:1)
[ui] L green border / dot on surface
  #1a6b00 on #ffffff  →  6.67:1  PASS (needs 3.0:1)
[ui] L green border on bg
  #1a6b00 on #f4f5f7  →  6.12:1  PASS (needs 3.0:1)
L warn
  #7f5200 on #ffffff  →  6.75:1  PASS (needs 4.5:1)
L info
  #1d4f9c on #ffffff  →  7.92:1  PASS (needs 4.5:1)
L gdi
  #7a5800 on #ffffff  →  6.51:1  PASS (needs 4.5:1)
D text
  #e8ecf1 on #141920  →  14.88:1  PASS (needs 4.5:1)
D muted surface
  #a4aeba on #141920  →  7.85:1  PASS (needs 4.5:1)
D muted surface-3
  #a4aeba on #242b36  →  6.34:1  PASS (needs 4.5:1)
[ui] D border-strong surface
  #7b8696 on #141920  →  4.79:1  PASS (needs 3.0:1)
[ui] D border-strong bg
  #7b8696 on #0c0f13  →  5.21:1  PASS (needs 3.0:1)
D primary btn text on logo orange
  #1a0d03 on #ff9a1f  →  8.97:1  PASS (needs 4.5:1)
D primary btn text, hover
  #1a0d03 on #ffae4d  →  10.35:1  PASS (needs 4.5:1)
[ui] D primary btn on bg
  #ff9a1f on #0c0f13  →  9.05:1  PASS (needs 3.0:1)
[ui] D primary btn on surface
  #ff9a1f on #141920  →  8.32:1  PASS (needs 3.0:1)
D accent text
  #ffa766 on #141920  →  9.22:1  PASS (needs 4.5:1)
[ui] D focus
  #ffa766 on #0c0f13  →  10.03:1  PASS (needs 3.0:1)
D danger btn
  #ffffff on #d6343b  →  4.76:1  PASS (needs 4.5:1)
D danger text
  #ff8f8a on #141920  →  8.03:1  PASS (needs 4.5:1)
D green text on surface
  #5ee21a on #141920  →  10.40:1  PASS (needs 4.5:1)
D green text on bg
  #5ee21a on #0c0f13  →  11.31:1  PASS (needs 4.5:1)
D green text on surface-3
  #5ee21a on #242b36  →  8.39:1  PASS (needs 4.5:1)
D badge-ok / privacy-on tint
  #5ee21a on #213d1f  →  7.06:1  PASS (needs 4.5:1)
[ui] D green border / dot
  #5ee21a on #141920  →  10.40:1  PASS (needs 3.0:1)
D warn
  #f2c14e on #141920  →  10.52:1  PASS (needs 4.5:1)
D info
  #8db8ff on #141920  →  8.77:1  PASS (needs 4.5:1)
D gdi
  #f4c54a on #141920  →  10.87:1  PASS (needs 4.5:1)
D nod
  #ff8076 on #141920  →  7.23:1  PASS (needs 4.5:1)
D nod on bg
  #ff8076 on #0c0f13  →  7.87:1  PASS (needs 4.5:1)
```

## Chat moderation and removing player data (measured with `contrast.go`)

Marked line: accent text and a 4 px bar on `surface-3` (the bar is also meaning in the text "Marked", not colour alone). The `.tag-*` classes are 14 px at every width and sit on a 16 to 18 % tint over the card.

| Pair | Light | Dark |
|---|---|---|
| marked label (accent text) on surface-3 | 5.64:1 | 7.44:1 |
| [ui] marked bar on surface-3 / on surface | 5.64:1 / 7.13:1 | 7.44:1 / 9.22:1 |
| marked message text on surface-3 | 14.38:1 | 12.01:1 |
| context lines, distance (muted) on surface | 8.06:1 | 7.85:1 |
| stat labels (muted) on surface-2 | 6.99:1 | 7.20:1 |
| tag-ok on tint | 5.22:1 | 7.41:1 |
| tag-warn on tint | 5.15:1 | 7.05:1 |
| tag-danger on tint | 5.02:1 | 6.04:1 |
| tag-accent on tint | 5.36:1 | 6.43:1 |
| warn text (refused, shared) on surface | 6.75:1 | 10.52:1 |
| note-error on surface | 6.57:1 | 8.03:1 |
