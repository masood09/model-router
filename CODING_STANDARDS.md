# Coding standards

Read during review. Mechanical rules live in `scripts/check.sh` and the tests
it runs; this file holds the judgement calls no check can make.

## Naming

- **Names and comments use `GLOSSARY.md` terms.** A word from a term's _Avoid_
  list in an added or edited line is a finding, unless it means something other
  than that term (for example, "up" for a process in **Running state**).

## Tests

- **Tests assert behaviour a caller can observe**: the result, the error, the
  action taken or the state reported, through the type's public methods. A
  test whose only check is that one method calls another (pure forwarding)
  is not written; the compiler and the tests of the callee already cover it.
