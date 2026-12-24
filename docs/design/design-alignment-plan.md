# Design alignment: the app matches the productivity wireframes

Source of truth: `docs/design/productivity-wireframes/` (light). Dark and Increase Contrast values are derived (D-152).

## Colours

| Token | Light | Dark |
| --- | --- | --- |
| page | F9F9F8 | 000000 |
| card | FFFFFF | 1C1C1E |
| card border | E4E3E0 | 38383A |
| control border | D4D3CF | 48484A |
| row divider | EFEEEC | 38383A |
| sidebar | F3F1EF | 1C1C1E |
| sidebar selected row | E5E5E9 | 3A3A3C |
| accent tint | F2EAF4 | 2E2133 |
| accent (text, glyph) | 692C70 | B39DDB |
| filled button | 692C70 | 7B4A9A |
| secondary text | 5C5C62 | AEAEB2 |

Status tones are unchanged. Status is a glyph and a word.

## Shape and type

Cards: radius 16, 1 pt border, no shadow. Section header: bold subheadline in the primary colour, above the card, count on the right in grey.
Top screens: large bold title and grey subtitle. Pushed screens: inline title. Primary button: filled plum, radius 12. Secondary: card fill and
control border. Destructive: red text. Screens with a main action have a white footer bar with a top line.

## Waves (items in one wave share no file)

1. Tokens and contrast tests.
2. Card, header and button components; accent colour asset; controls that put white on the accent use the filled-button colour.
3. Screens, in parallel: review, tools, routines, unbuilt screens (gallery only), Code lists, session chrome.
4. Drawer: Code and Productivity areas, other-area bar, productivity sidebar, "Tools and settings".
5. Tests, simulator screenshots in light and dark, results.

## Limits

- The iPad three-column layout, week grid and timeline are not built (PLAN 15.1 to 15.4). iPad gets the colours and cards.
- Today, Upcoming, Tasks and the asleep screen have no gateway data. They are restyled in the sample gallery and get no row in the app.
- Chat rows: colour changes only. No font, padding or radius change (D-129, D-135, D-137).
- Approval screens keep every argument, the lazy end marker and the one-second settle.
- System segmented pickers, navigation bars and accessibility identifiers stay.
