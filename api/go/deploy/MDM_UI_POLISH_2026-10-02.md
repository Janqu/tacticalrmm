# MDM interface polish

Applied `ecc:make-interfaces-feel-better` to
`frontend/src/components/qdt/MobileDevices.vue`.

| Principle | Before | After |
| --- | --- | --- |
| Typography | Quasar overrode Tailwind: wizard heading measured 60px | Scoped headings; wizard 22px, section headings 16px, balanced wrapping |
| Hit areas and focus | Shared buttons used 32–36px height | MDM buttons at least 44px; explicit visible keyboard focus |
| Spacing and depth | Large heading crowded the stepper | Separate padded header/footer, transparent stepper, 16px outer/8px inner radii and subtle shadows |
| Empty state | Warning icon and “Keine Geräte vorgemerkt” | Neutral device icon and instructions; different copy when filters are active |
| Motion and counters | Inherited animation and proportional counters | Scoped color/shadow transitions, reduced-motion support and tabular counters |

The first polished frontend is live in
`/var/www/rmm/releases/qdt-web-mdm-polish-20261002`; its source archive and manifest
are preserved in `ignore/mdm-polish-production-20261002/release.tar.gz`.
Server backup and verification: `/root/qdt-mdm-polish-20261002/`.
All public JS/CSS/index hashes matched after nginx reload. The first check raced
the reload and restored the old frontend; the bounded readiness retry passed.
The Go API and database were not changed by this frontend release.

Fifteen MDM tests, ESLint and the production build passed. Browser inspection
confirmed the 22px heading and improved desktop layout. A 390px-wide check found
that the stepper wrapped into two rows; an additional scoped nowrap/min-width
fix and shorter help link are built and packaged under
`ignore/mdm-polish-production-20261002/mobile-followup/` but not deployed because
SSH access stopped working. The current source includes that follow-up.

Backend work continued separately in
`output/qdt-rmm-go/deploy/NATIVE-SCHEDULER-HANDOVER.md`.
