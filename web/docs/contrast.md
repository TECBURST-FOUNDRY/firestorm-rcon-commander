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

Desktop shell and table (from 1024 px):

```
L text on selected row
  #12161b on #feefdb  →  16.07:1  PASS (needs 4.5:1)
L gdi on selected row
  #7a5800 on #feefdb  →  5.77:1  PASS (needs 4.5:1)
L nod on selected row
  #b42318 on #feefdb  →  5.82:1  PASS (needs 4.5:1)
L muted on selected row
  #48515c on #feefdb  →  7.13:1  PASS (needs 4.5:1)
L text on open row
  #12161b on #e2e5ea  →  14.38:1  PASS (needs 4.5:1)
L gdi on open row
  #7a5800 on #e2e5ea  →  5.16:1  PASS (needs 4.5:1)
L nod on open row
  #b42318 on #e2e5ea  →  5.21:1  PASS (needs 4.5:1)
L warn on open row
  #7f5200 on #e2e5ea  →  5.35:1  PASS (needs 4.5:1)
[ui] L mark of the open row
  #8f4200 on #e2e5ea  →  5.64:1  PASS (needs 3.0:1)
[ui] L focus on open row
  #8f4200 on #e2e5ea  →  5.64:1  PASS (needs 3.0:1)
[ui] L focus on selected row
  #8f4200 on #feefdb  →  6.31:1  PASS (needs 3.0:1)
L danger text in a menu row under the pointer
  #b42318 on #e2e5ea  →  5.21:1  PASS (needs 4.5:1)
L active tab
  #8f4200 on #f4f5f7  →  6.53:1  PASS (needs 4.5:1)
L tab, not active
  #48515c on #f4f5f7  →  7.38:1  PASS (needs 4.5:1)
[ui] L outline of the chosen filter
  #6b7480 on #e2e5ea  →  3.75:1  PASS (needs 3.0:1)
L tooltip
  #f4f5f7 on #12161b  →  16.65:1  PASS (needs 4.5:1)
L notice at the lower edge
  #7f5200 on #dfd8cb  →  4.77:1  PASS (needs 4.5:1)
L table head
  #48515c on #edeff2  →  6.99:1  PASS (needs 4.5:1)
D text on selected row
  #e8ecf1 on #352b20  →  11.66:1  PASS (needs 4.5:1)
D gdi on selected row
  #f4c54a on #352b20  →  8.52:1  PASS (needs 4.5:1)
D nod on selected row
  #ff8076 on #352b20  →  5.67:1  PASS (needs 4.5:1)
D muted on selected row
  #a4aeba on #352b20  →  6.15:1  PASS (needs 4.5:1)
D text on open row
  #e8ecf1 on #242b36  →  12.01:1  PASS (needs 4.5:1)
D gdi on open row
  #f4c54a on #242b36  →  8.77:1  PASS (needs 4.5:1)
D nod on open row
  #ff8076 on #242b36  →  5.84:1  PASS (needs 4.5:1)
D warn on open row
  #f2c14e on #242b36  →  8.49:1  PASS (needs 4.5:1)
[ui] D mark of the open row
  #ffa766 on #242b36  →  7.44:1  PASS (needs 3.0:1)
[ui] D focus on open row
  #ffa766 on #242b36  →  7.44:1  PASS (needs 3.0:1)
[ui] D focus on selected row
  #ffa766 on #352b20  →  7.23:1  PASS (needs 3.0:1)
D danger text in a menu row under the pointer
  #ff8f8a on #242b36  →  6.48:1  PASS (needs 4.5:1)
D active tab
  #ffa766 on #0c0f13  →  10.03:1  PASS (needs 4.5:1)
D tab, not active
  #a4aeba on #0c0f13  →  8.54:1  PASS (needs 4.5:1)
[ui] D outline of the chosen filter
  #7b8696 on #242b36  →  3.86:1  PASS (needs 3.0:1)
D tooltip
  #0c0f13 on #e8ecf1  →  16.19:1  PASS (needs 4.5:1)
D notice at the lower edge
  #f2c14e on #352f1e  →  7.94:1  PASS (needs 4.5:1)
D table head
  #a4aeba on #1b212a  →  7.20:1  PASS (needs 4.5:1)
```
