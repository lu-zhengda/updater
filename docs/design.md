# Design Taste

The brief and the product's existing design system win over everything below. Refinement keeps the incumbent look; only an approved redesign replaces it.

## 0. Before pixels: decide, don't default
- Write one line each: who uses this, the one task or action, and the one thing they should remember.
- Every visual choice should trace to the product, the brief, or the platform. If it "just happened" (default font, template layout, gradient nobody asked for), cut it.
- Mirror test: would a neighboring product in the same category get this exact page? If yes, change one structural decision.
- Slop has three layers. Fix the deepest broken one first: **conceptual** (hollow headline, invented stats, missing states) > **structural** (hero template, 3-card grid, KPI row, bento) > **visual** (colors, radii, shadows). Repainting a hollow page is cosmetic.
- Never invent metrics, testimonials, logos, customers, or urgency.

## 1. Visual direction and restraint
- Spend boldness in one place: one signature element (the real product doing its job, a live tool, or a strong typographic idea). Keep everything around it quiet.
- Show the product in the default view. For utility tools, the tool itself (input, result, player) is the hero.
- One accent hue, spent on the primary action, active state, and focus. Derive it from the brand hue, not a stock indigo. Neutrals carry the rest, tinted slightly toward the anchor hue; avoid pure `#000`/`#FFF` surfaces.
- Current AI visual clusters to avoid unless the brief asks for them: purple-to-blue gradients; cream + high-contrast serif + terracotta; near-black + acid-green accent; identical rounded cards with the same soft shadow; gradient text; glass/blur as decoration; glow shadows.
- Template chrome to delete on sight: eyebrow/kicker labels above headings; tracked ALL-CAPS labels; `01`/`02`/`03` numbering unless the content is a real sequence; one italic or colored word inside a heading; `A · B · C` middle-dot meta strings; `→` glued to links; emoji or Unicode glyphs as icons; a colored bar down one side of a rounded card; cards inside cards.
- Structure is information: borders, dividers, and labels must encode something. Group with proximity and spacing before adding containers. Surface ladder: whitespace → hairline → tinted well → card (border OR shadow, never both), keeping cards for independently interactive or distinct items.
- Icons come from one family with one stroke weight; on Apple platforms, use SF Symbols.

## 2. Typography, spacing, density, hierarchy
- At most 2 font families and 3 weights per page. Hierarchy comes from size + weight + color together, not size alone.
- Web body ≥ 16px; measure 45–75ch; line-height 1.5–1.65 for body, 1.0–1.15 for display.
- Size-specific tracking: tighten display (`-0.02em` to `-0.04em`, never past `-0.04em`), keep body near `0`.
- `text-wrap: balance` on headings, `pretty` on body. Use `tabular-nums` on figures that compare or update (counts, durations, times, tables).
- Spacing on a 4-based scale (4 / 8 / 12 / 16 / 24 / 32 / 40 / 64). Tight within groups, generous between them, and more space above a heading than below it. Use `gap` for siblings.
- Concentric nested radii: `inner = outer - padding`. Keep one stated radius scale.
- Contrast: body text ≥ 4.5:1, large text and control edges ≥ 3:1. On colored surfaces, tint secondary text from that hue rather than neutral gray. Check dark mode separately.
- Squint test: blurred or at quarter size, the primary element, secondary element, and major groups should still read in order.
- Copy: headings name the task or result. Buttons use action verbs, and the same action keeps the same label everywhere. Errors say what happened and how to fix it. Swap test: rewrite any headline that would fit a competitor using a noun only this product has. Try removing a subtitle, wrapper, or repeated count before rewriting it.

## 3. Interaction and motion
- Frequency gate first. Seen 100+ times a day (keyboard shortcuts, tab switches, navigation): no animation. Tens a day (hover, row select): barely perceptible, `<150ms`. Occasional (menus, sheets, toasts): standard. Rare or first-run: delight is allowed. Never animate keyboard-initiated actions. Deleting an animation is often the best move.
- Every animation names its purpose: feedback, spatial continuity, state change, preventing a jarring cut, or explanation.
- Durations: press 100–160ms; tooltips/popovers 125–200ms; dropdowns 150–250ms; modals/sheets/drawers 200–500ms. UI stays under 300ms. Exits are faster than entrances (~60–75%).
- Easing: strong ease-out for enter and exit (`cubic-bezier(0.23, 1, 0.32, 1)`); ease-in-out for on-screen movement; linear only for progress. Never `ease-in` on UI.
- Press feedback lands on pointer/touch-down: `scale(0.97)` on buttons and cards, background highlight (not scale) on list rows.
- Enter from `scale(0.95)` + opacity, never `scale(0)`. Popovers and menus scale from their trigger; modals stay centered. Exit along the same path as the entrance.
- Use transitions, not keyframes, for anything that can be re-triggered quickly (toasts, toggles).
- Springs for anything a finger or pointer drives: critically damped (damping 1.0, response 0.3–0.4s) by default; bounce (~0.8) only when the gesture carried momentum. Start from the live on-screen value, hand off release velocity, commit flicks by velocity (~0.11 px/ms) not distance alone, rubber-band past boundaries, and never lock input during a transition.
- Animate `transform` and `opacity` (blur, clip-path, and shadow only if smooth). Never `transition: all`, and never animate width/height/top/left. Prefer CSS animations over JS for predetermined motion.
- One authored motion moment per page at most. No identical fade-up on every section, no parallax, no custom cursors, no infinite loops other than loaders.
- `prefers-reduced-motion`: replace movement with short cross-fades while keeping opacity/color changes that aid comprehension. Gate hover effects behind `@media (hover: hover) and (pointer: fine)`.
- Review motion in slow motion or frame by frame, and again later with fresh eyes.

## 4. Critique and polish loop (before handing back)
1. Render it. Web: screenshots at 1280–1440px wide and at 390px wide (use a 390px iframe if headless `--window-size` crops narrow viewports). Apple: Simulator or real-device screenshots for each shipped device class. Never judge from code alone.
2. Walk the real path with real content: longest strings, empty, loading, error, success, disabled, offline. Exercise the action the UI promises.
3. Triage in order: (1) broken or blocked tasks and misleading state; (2) missing states; (3) hierarchy, flow, responsive, and system drift; (4) visual and motion inconsistencies; (5) cleanup. Don't polish one corner while the rest sits below the bar.
4. Mechanical counts: accent hues = 1; radii all from the stated scale; emoji in chrome = 0; gradients without a brand reason = 0; duplicate labels for one intent = 0; eyebrows = 0; nested cards = 0. A failed count is a fix, not a judgment call.
5. Ask someone seeing the screenshots for the first time to critique them. Fix the single highest-impact issue, re-render, and stop after at most 3 rounds, keeping the best candidate.
6. Before/after comparisons use the same starting state (data, filters, scroll, viewport, theme).
7. Report what was actually verified and what wasn't (for example, "not checked on a real phone").

## 5a. Web utility and SEO sites
- Treat utility sites as Operate surfaces: people come to finish a task. Precision, scanability, and familiar patterns beat expression. Put the tool above the fold and keep marketing sections below or out.
- Performance is design: reserve space for images and results (avoid CLS), keep the tool usable before JS finishes, don't let animation delay input, and prefer CSS over adding JS/motion libraries to stay inside bundle budgets.
- Mobile web tells: inputs ≥ 16px (prevents iOS zoom; never disable zoom); `100dvh` for app shells and `100svh` for heroes instead of `100vh`; `viewport-fit=cover` + `env(safe-area-inset-*)`; no stuck hover after tap; remove tap flash (`-webkit-tap-highlight-color`); `touch-action: manipulation`; `user-select: none` on controls only.
- SEO pages: one clear H1, heading levels that step one at a time, real text (not text in images), `lang` set, and content visible without JS or animation. Check localized pages for wrapping and expansion.
- Theme browser surfaces from the palette: selection, caret, focus ring, scrollbars, underline offset.
- Use `overflow-x: clip` on `html`/`body` (not `hidden`, which breaks `position: sticky`), and `minmax(0, 1fr)` on image grid tracks.

## 5b. Native Apple apps (iOS, watchOS, macOS)
- Slop test: would a fluent Apple user trust this, or pause at off-spec controls? Avoid "ported from a website" tells (rebuilt nav bars, custom back gestures, web-shaped buttons, hover-only affordances). Default to system components and depart only for a reason the user would thank you for.
- iOS structure: tab bar for 2–5 top-level sections (sections, never actions), `NavigationStack` for hierarchy, sheets for self-contained tasks. Keep edge-swipe back working. Use large titles on top-level screens and lay out inside safe areas.
- Navigation grammar: push goes deeper; one-way doors (finished onboarding, completed purchase) leave the stack. Block back only during an irreversible request or for unsaved work in a modal. Deep links land with a real stack underneath.
- 44×44pt minimum targets. Dynamic Type via system text styles, no hard-coded sizes; 11pt floor, Body 17pt. SF for UI text; a brand face only for display moments.
- Semantic system colors (`label`, `secondaryLabel`, `systemBackground`, `separator`, `tint`), one tint for interactive elements, and Dark Mode designed and tested as a first-class appearance.
- Liquid Glass (iOS 26) belongs only on the navigation layer floating above content (bars, toolbars, sheet chrome), never on lists, cards, or content. Never stack glass on glass; use concentric corners; tint only when it carries meaning.
- Use system controls (`Toggle`, `Picker`, alerts, context menus, swipe actions) and inset-grouped lists for settings rather than bespoke card stacks.
- Motion: system transitions by default; springs for gesture-driven elements; haptics only for meaningful confirmation. Honor Reduce Motion, Reduce Transparency, and Increase Contrast.
- watchOS: glanceable, one primary action per screen, SF Compact, large tap targets.
- macOS: standard window, toolbar, menu-bar, and settings patterns; full keyboard access and visible focus; pointer-density spacing; respect system accent and appearance. Verify with real app screenshots on macOS in light and dark mode.
- Verify native UI with Simulator or device screenshots, including dark appearance and a large Dynamic Type size, and state which produced the evidence.
