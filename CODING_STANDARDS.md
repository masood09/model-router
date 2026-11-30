# Coding standards

Read during review. Mechanical rules live in `scripts/check.sh` and the tests
it runs; this file holds the judgement calls no check can make.

## Tests

- **Tests assert behaviour a caller can observe**: the result, the error, the
  action taken or the state reported, through the type's public methods. A
  test whose only check is that one method calls another (pure forwarding)
  is not written; the compiler and the tests of the callee already cover it.
