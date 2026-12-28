The repo's tests fail after the changes on this branch. This is the end of their output:

{{ data(inputs.previous.log) }}

Fix the cause. Change the tests only if a test is wrong, not to make a real failure pass. Run the failing tests again before you finish.

If the failure isn't in the code (a database or service that isn't running, a missing tool), don't work around it: ask with `ask_human`, and say what's missing.

When you're done, call `set_output` with a `summary` of what you fixed.
