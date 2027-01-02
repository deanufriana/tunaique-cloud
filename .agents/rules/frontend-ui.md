---
description: Vue 3 + Tailwind v4 + reka-ui component composition, view states, accessibility, and form patterns for web/.
---

# Frontend UI Composition, Accessibility & Forms

Visual tokens, spacing, and typography live in [`README.md`](../../README.md#web-portal) and `web/src/assets/main.css`. Tech stack, API contract (`lowerCamelCase`, `X-Store-Id`), and commands (`make web-check`, `make web-build`) live in [`.agents/rules/web-frontend.md`](web-frontend.md). This file covers component composition, view states, accessibility, and forms inside `web/`.

## 1. Top Mistakes (check before finishing)

```vue
<!-- ❌ -->
<Button class="h-8 px-3 text-xs"><Loader2 class="mr-2 size-4 animate-spin" /><span>Save</span></Button>
<div class="space-y-4 text-gray-600 dark:text-gray-300">…</div>
<div @click="openDetail(item)">…</div>
<button @click="alert('Saved')">Save</button>

<!-- ✅ -->
<Button size="sm" :disabled="saving"><Loader2 v-if="saving" class="size-4 animate-spin" /> Save</Button>
<div class="flex flex-col gap-4 text-muted-foreground">…</div>
<button type="button" class="text-left" @click="openDetail(item)">…</button>
<Button @click="toast.success('Saved')">Save</Button>
```

## 2. Primitives, Icons & Toasts

- Reuse primitives in `web/src/components/ui/` (built on `reka-ui` + Tailwind v4):
  `Button`, `Input`, `PasswordInput`, `Dialog`, `Accordion`, `StatusBadge`, `ThemeToggle`, `BrandLogo`, `Toaster`.
- Extend `web/src/components/ui/` when a new reusable primitive is needed rather than duplicating ad-hoc markup across pages.
- Icons: import components from `@lucide/vue` and pass them as component objects, never string names.
- Toasts: use `useToastStore()` from `@/stores/toast` (rendered by `Toaster.vue`). Never call `alert()` or `confirm()`.

## 3. Composition Rules

- **Overlays (`Dialog`)**: every dialog has a title (`class="sr-only"` if visually hidden) and avoids manual `z-*`. Wrapper dialogs use `const open = defineModel<boolean>('open', { default: false })` so callers bind `v-model:open`. Reset draft form state when opened/closed.
- **Navigation**: use `<RouterLink>` from `vue-router` for internal links (never raw `<a href="/app/...">`).
- **Action bars**: long labels use `truncate min-w-0 flex-1` so buttons never wrap awkwardly or overflow.
- **Semantic colors**: prefer theme tokens (`text-muted-foreground`, `bg-card`, `text-destructive`, `border-border`) over hardcoded `gray-*` utilities so light/dark mode stays consistent.
- **Permissions / RBAC**: gate `adminOnly` views and actions via `useAuthStore()` (`@/stores/auth`) and `useOpsAuthStore()` (`@/stores/opsAuth`) per [`.agents/rules/web-frontend.md`](web-frontend.md). Hiding UI is not security — the backend must enforce RBAC too.

## 4. View States (every data view)

Every view that loads data handles all four states explicitly:

| State | Render |
| --- | --- |
| Loading (first load) | Skeleton / placeholder matching the final layout. Spinner only for in-place refresh or button actions. |
| Error | Inline destructive alert showing the RFC 7807 `detail` (or fallback message) and a Retry button that re-fetches. |
| Empty | Clear message explaining *why* (first run vs. no filter matches) with the next action right below it. |
| Success | Content. Keep stale data visible during refresh instead of flashing a loading screen. |

## 5. Accessibility (WCAG 2.2 AA)

- Icon-only buttons need `aria-label` (`title` alone isn't enough).
- Everything must be reachable and usable with the keyboard. Never remove focus rings. Clickable cards or rows use a real `<button>` or `<RouterLink>`, never `<div @click>`.
- Never use color alone to convey status. Pair `StatusBadge` with text.
- Live async results (exports, background refreshes) announce via `useToastStore()` or an `aria-live="polite"` region.
- Respect `prefers-reduced-motion`; use motion only for state feedback.
- Do not block zoom (`user-scalable=no` / `maximum-scale=1`).

## 6. Forms & Validation

- Pair every label and control with Vue's `useId()`: `<label :for="id">` + `<Input :id="id">`.
- Field errors: set `:aria-invalid="!!errors.field"` and `:aria-describedby="`${id}-error`"` pointing to `<p :id="`${id}-error`" class="text-xs text-destructive">`. Move focus to the first invalid field on submit.
- Submit: disable the button and show a spinner while pending. Show server errors inline (from RFC 7807 `detail`) above form actions and confirm success with `useToastStore()`.
- Layout: `grid grid-cols-1 md:grid-cols-2 gap-4` for multi-column forms.
- API payloads: send strict `lowerCamelCase` keys matching [`docs/openapi.yaml`](../../docs/openapi.yaml) and include `X-Store-Id` on store-scoped requests.
