Merging the base branch into this branch's pull request ({{ inputs.pr }}) left conflicts. These files have git's conflict markers (`<<<<<<<`, `=======`, `>>>>>>>`) in them:
{% for f in steps.merge.output.conflicts %}
- {{ f }}{% endfor %}

## How to work

- Fix each conflicted file so it keeps the intent of both sides: this branch's change and what the base changed. Remove every marker.
- Don't drop either side's work to make the conflict go away. If you can't tell what is right, set `resolved` to false and say why.
- Check that the code still builds, and run the tests of the files you touched.
- Don't commit or push, and don't run `git merge --abort` or `git reset`. The merge is in progress; Minimill finishes it, and pushes only after a person approves.

When you're done, call `set_output` with:
- `resolved`: true if every conflict is fixed and no marker is left; false if not.
- `summary`: how you resolved the conflicts, or why you didn't, in a few sentences.
