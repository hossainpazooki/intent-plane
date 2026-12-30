# Unit records: a log of what probes showed

A probe is a program or a test that was run against this code, or beside it,
and is not part of this tree. This page logs what probes of the unit records
(`CONTRACT.md` §2.6) showed. An entry says what was tried, or what was seen in
that case. It is not a rule and not a promise.

- The log is not complete. It holds what was tried, not what can happen.
- It is not part of `CONTRACT.md` §5.4 claim 22, and it does not say which
  tests hold what.
- Every probe was run at least once. Where an entry gives a number of runs, the
  observation rests on that number.
- The entries were made before this page was added, on the code as it stood
  then. Nothing in this tree runs a probe again.
- Since 2026-12-30 each key's tombstone has a file of its own, and no command
  replaces what stands in the file that all keys share. Where an entry speaks
  of the tombstone's file, or of one tombstone in place of another, it is about
  the code before. The last section is about the code since.

## Who can file the record of a unit and version

- a different record by the same key at a name where its record stood was refused.
- a key that does not own a unit's version 1 filed the record of its version 2.
- `PublishRecord` refused a record that lists a plain specification first.

## A later revoke by another key

- after a `stop` that exited zero and a later `revoke` of the hash by a third key, a gate that honors the record and lacks that key resolved it. Since 2026-12-30 it refuses (`TestAStopOutlivesAnotherKeysRevocation`).
- a third key of the trust root, which neither attested a specification nor owns its record, revoked it.

## Two keys under one key id

- with two keys under the owner's key id in two trust roots, the `stop` exited zero and a gate whose trust root holds the other key resolved the specification.
- with a key file that states the owner's key id and holds another key, a `stop` did not exit zero on a tombstone signed through that key file, which carries the owner's key id and the other key's signature.

## A tombstone the gate cannot read, or that was removed

- with a second handle open on the tombstone's file that shares no access (on Windows, opened by the test's own process, in which the gate also ran), three declarations under the specification, each with its own key, read in turn: the first, made before the handle was opened, refused as revoked; the second, made while it was open, granted; the third, made after it was closed, refused as revoked again, the file's bytes unchanged. Since 2026-12-27 the store answers revoked, with the reference `unreadable-tombstone`, while such a handle is open (`TestATombstoneHeldByAnotherProgramRevokes`, on Windows), and the gate refuses (`TestATombstoneTheGateCannotReadRefuses`, over a torn file).
- after a `stop` that exited zero a specification of the unit answered revoked, and with its tombstone's file then removed and the record's file left, the same store resolved it.

## Other limits of what a gate answers after a stop that exited zero

- with the record's file removed and another record filed in its place by another key, a gate that holds only that key resolved the specification, the tombstone unchanged.
- a declaration that the gate had last asked about before the tombstone landed was granted.
- over a record put in the store by hand that lists a plain specification the owner had revoked earlier and one of the unit's own, a `stop` exited zero, and a store under a trust root that holds only the key that attested them then resolved the plain specification and answered unattested for the unit's own.
- where the owner's earlier tombstone carried an empty reference, a declaration made after it stood read `unevaluable:unattested-spec`, and of 400 declarations in flight while it landed 266 read `revoked:` with nothing after it in one run and 268 in a second, while of 60 in a third run none did.

## A tombstone's file under two names, or one the command cannot read or write

- with the tombstone names of two listed specifications of the unit as two names of one file, which held the owner's earlier tombstone on the first, a `stop` wrote its tombstone on the second into that file and did not exit zero; the first specification then resolved, and a second `stop` did not exit zero either.
- with the tombstone name of the unit's own specification as a second name of the file that held another key's tombstone on a listed plain specification, a `stop` said that it wrote nothing for the plain one, wrote its own tombstone through that file and did not exit zero; the plain specification, revoked before, then resolved.
- with a second handle open on a tombstone's file that shares writing and not reading (on Windows, opened by the test's own process), a `stop` wrote its own tombstone in place of the owner's earlier one, and in a second store in place of another key's, of which it printed no line; neither exited zero.
- with another key's tombstone in a file that the command could read and not write (on Windows, by the read-only attribute), a `stop` printed the line that it was replacing that tombstone, with its signer and its reference, and then that access was denied; the file was unchanged and the exit was not zero.

## What a stop does, leaves and prints

- a `stop` run as a process beside a serving gate.
- a `stop` with the owner's key under a trust root that does not honor the record (run twice: it did not exit zero and the specification still resolved).
- a listed hash whose stored payload the parser refuses (at three runs of the `stop` nothing was written for it and the exit was not zero).
- a `stop` with another key of the trust root left that key's own tombstone on the listed hash unchanged.
- a `stop` of version 1 left a specification of a version 2 that was already on file resolving.
- an earlier tombstone of the owner's with an empty reference was left unchanged.
- no copy of a replaced tombstone stayed in the store's folder.
- of a replaced tombstone with two signers the line printed named the first, and of one whose signer the command's trust root does not hold, that signer's key id was not printed.
- a second `stop` over a record that lists a plain specification did not exit zero either, nor did one run with the first specification stopped already and the second one's envelope gone.
- over a stored envelope whose file held a single brace, which does not parse, a `stop` did not exit zero and left another key's tombstone on that hash unchanged.

## The walk from a grant to a unit

- the walk over a feed the server wrote (`TestExplainAGrantedStep` writes its steps and its feed lines itself).
- the walk under a trust root that does not verify the stored envelope (the attester's key absent, or held under another key id: the stored specification was then not read).
- with two `ACHIEVED` records for a key, the unit of each was printed.

## A changed specification, and an older gate

- a specification whose unit version was changed under its signature did not verify.
- that a gate built from the commit before the unit-record amendment refuses a unit specification (also read in that commit's parser).

## A file for each key's tombstone (2026-12-30)

These were run with the commands and the gate as programs of their own, beside those of v0.1.0 and of v0.1.1 on one store, on Windows, Linux and macOS. The gate asked did not hold the third key.

- after the owner's `stop` and a third key's `revoke`, by this version or an older one, the gate refused with the owner's reference.
- after a `stop` by an older command, and that command's `revoke` by the third key, with the specification gone from the store, a `stop` did not exit zero; after a `revoke` of the hash by the owner's key and a second `stop`, which exited zero, the specification was put back and the gate refused.
- a gate of v0.1.0 and one of v0.1.1 approved while the shared file was missing or held the third key's tombstone alone, and refused once a repeated `stop` had filled the missing one.
- five commands at once on one hash (the owner's `stop`, a `revoke` by each of three keys, and the third key's by an older command), in 40 rounds on Windows and 60 on Linux and on macOS beside each older version: every command exited zero, and each key's own file stood.
- the owner's `stop` and an older command's `revoke` by the third key at once, with the specification gone and the owner's stop in the shared file alone, in as many rounds: the `stop` exited zero exactly where the owner's own file stood afterwards. In the other rounds the older command had taken the owner's tombstone away first.
- on a disk image formatted as exFAT, which makes no hard links (macOS): `revoke` and `stop` gave the same answers as elsewhere. `publish-record` failed there, as it does in v0.1.1, so the record was copied into the store by hand.
