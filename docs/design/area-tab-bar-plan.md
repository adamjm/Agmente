# Bottom tab bar: switch between Code, Projects and Productivity

Date: 2026-12-24. Status: approved by the owner on 2026-12-24 with the choices in section 7 (D-156, PLAN phase 16). No code is written.

## 1. Goal

Switch between kinds of work with one tap from the main screen, including from inside a session. Reference: the Claude iOS app, which keeps a tab bar under the prompt bar (owner's screenshots, 2026-12-24).

Today the switch is the Code / Productivity segment at the top of the drawer (D-152): open the drawer, then tap. A session gives no sign that the other area exists, apart from the drawer's "waiting" bar.

## 2. The bar

```
│ transcript                              │
│ [ + ]  Ask the agent             [ ↑ ]  │  composer, unchanged
│ context chip                            │
│    Code        Projects     Productivity │  new
```

| Tab | Root screen | Badge |
| --- | --- | --- |
| Code | The code session list (new, reuses `SidebarGatewaySections`) | Code approvals waiting |
| Projects | `ProjectsView` | none |
| Productivity | `TodayView` | Workspace approvals and proposals waiting |

| Situation | Bar |
| --- | --- |
| Gateway with the productivity workspace | Code, Projects, Productivity |
| Gateway without it | Code, Projects |
| Plain ACP or Codex server | No bar; the app is as today |
| Software keyboard up | Hidden |
| Width of 700 pt or more (pinned column, D-154) | The same tabs at the foot of the column |
| macOS | No bar; the drawer segment stays |

"Session type" here means the area of the app. Choosing the agent (Bob, Claude Code, omp) is a property of one session (D-125) and is not part of this bar.

## 3. Behaviour

- Code and Projects remember their own screen. Leaving Code from inside a session and coming back returns to that session.
- Productivity always opens on Today, whatever was open there before.
- Tapping the selected tab again returns to that tab's root.
- A session belongs to the tab of its project: the productivity workspace means Productivity, anything else means Code. A session whose project is not known counts as Code (the rule `AreaRules` already uses).
- A project screen, and a session opened from it, stay in the Projects tab.
- A deep link or a notification tap selects the right tab, then opens the session. It still only navigates (D-041).
- The chosen tab is stored on the device. A server change resets to Code, as `ProductivityAreaModel.reset` does now.
- The drawer stays, with its menu button and edge swipe. Its content follows the tab (Projects shows the code content). Its segment and `OtherAreaBar` are removed where the tab bar shows; the badges replace the bar.
- In the pinned column, the tabs change both the column and the main area. Code shows the session list in the column, so its main area with no session open is `NoSessionOpenView`, not a second copy of the list. Projects keeps the code list in the column and shows `ProjectsView`. Productivity shows its sidebar and Today (this replaces the Approvals start screen of D-154).

## 4. Build

A custom bar under the existing `NavigationStack`, not SwiftUI's `TabView`.

- The app has one `navigationPath` that is the source of truth for the main area (D-109), and one selected session in the model. `TabView` would need a stack per tab and would change how the drawer sits over the content.
- The cost: the bar's accessibility (selected trait, large content viewer, badge labels) is ours to do.

| Piece | File | Job |
| --- | --- | --- |
| Tab model (pure) | `ACPCode/Fork/Navigation/AreaTabs.swift` | Which tabs show; saved path per tab; select and reselect; which tab owns a destination |
| Bar view | `ACPCode/Fork/Navigation/AreaTabBar.swift` | Three items, badges, accessibility |
| Code root | `ACPCode/Fork/Navigation/CodeSessionsView.swift` | Session list and New session in the main area |
| Hook | `ACPCode/ContentView.swift` | `VStack { NavigationStack; AreaTabBar }`, or the bar under the column's content when pinned; swap `navigationPath` on a tab change |
| Cleanup | `AreaSwitch.swift`, `AreaModel.swift` | Segment on macOS only; area follows the tab |

The place to be careful is `ContentView`'s `onChange(of: model.serverSessionId)`. It rewrites `navigationPath` to the new session. With tabs it must write to the path of the tab that owns that session, or a session that starts or reconnects would pull the person out of another tab.

## 5. Tasks

See PLAN phase 16. About: 16.1 small, 16.2 medium, 16.3 medium, 16.4 small, 16.5 small.

## 6. Not verified

- Whether rebuilding a session view on a tab switch keeps the scroll position and the D-135 row window. It likely does not. The draft should survive, because `ComposerDraft` belongs to the session view model; confirm that the view model is kept.
- Whether reopening a session on each return costs anything visible on a long thread.
- How the bar behaves with the keyboard and the UIKit chat list, and with the home indicator.
- The bar takes about 50 pt from the transcript (estimate).

## 7. Owner's choices (2026-12-24)

1. Three tabs: Code, Projects, Productivity.
2. The drawer segment is removed where the bar shows.
3. Productivity always opens on Today.
4. A wide iPad has the same tabs at the foot of the side column.
