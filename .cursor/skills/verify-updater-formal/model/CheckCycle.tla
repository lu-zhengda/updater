----------------------------- MODULE CheckCycle -----------------------------
\* One installed app with a known update waiting for the running process.
\* A refresh may overlap a preference change. A quit check and a refresh
\* exclude each other under menubarApp.mu. "disabled" includes pin and ignore.
CONSTANT Fault
VARIABLES enabled, queued, pending, unchecked, hint, phase, captured, last
vars == <<enabled, queued, pending, unchecked, hint, phase, captured, last>>

Init == /\ enabled = TRUE /\ queued = TRUE /\ pending = TRUE
        /\ unchecked = FALSE /\ hint = FALSE
        /\ phase = "idle" /\ captured = FALSE /\ last = "known"

\* checkAs has checked the running app. Its result has not been published.
Begin == /\ phase = "idle" /\ queued
         /\ phase' = "checking" /\ captured' = enabled
         /\ UNCHANGED <<enabled, queued, pending, unchecked, hint, last>>

\* mutate revokes the outstanding wait even during a scan.
Disable == /\ enabled /\ enabled' = FALSE /\ queued' = FALSE
           /\ UNCHANGED <<pending, unchecked, hint, phase, captured, last>>

\* settle and preservedDeferredAfterRefresh, then prune against live settings.
Finish(answer) ==
    /\ phase = "checking"
    /\ phase' = "idle" /\ last' = answer
    /\ pending' = IF answer = "unknown" THEN pending /\ Fault # "forget"
                  ELSE answer = "known"
    /\ queued' = ((IF Fault = "stale" THEN captured ELSE enabled)
                 /\ (answer = "known" \/ (answer = "unknown" /\ queued /\ Fault # "drop")))
    /\ unchecked' = (answer = "unknown" /\ Fault # "silent")
    /\ UNCHANGED <<enabled, captured, hint>>

\* retryExited consumes a wait once. A failed recheck offers a manual retry.
QuitFailure ==
    /\ phase = "idle" /\ queued
    /\ last' = "quit failed" /\ queued' = FALSE
    /\ unchecked' = TRUE /\ hint' = (Fault # "no hint")
    /\ UNCHANGED <<pending, phase, enabled, captured>>

Done == /\ phase = "idle" /\ ~queued /\ UNCHANGED vars
Next == Begin \/ Disable \/ Finish("known") \/ Finish("unknown")
        \/ Finish("current") \/ QuitFailure \/ Done
Spec == Init /\ [][Next]_vars

ConsentWins == queued => enabled
KeepWaiting == (enabled /\ last = "unknown") => queued
KeepKnownUpdate == pending = (last # "current")
ReportFailure == unchecked = (last \in {"unknown", "quit failed"})
OfferRetry == (last = "quit failed") => (hint /\ ~queued)
=============================================================================
