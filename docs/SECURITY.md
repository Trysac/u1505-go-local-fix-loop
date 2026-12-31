# Security

`fix-loop` runs a command on your machine and lets a language model change the files it uses.

## Defended

- **Files that can change.** Only the exact files in `--editable`. Absolute paths and paths that leave the repository are refused, and symbolic links are not followed. This covers the edits of the model; the check command itself can write anywhere.
- **No shell.** The check command is a program with its arguments, split at spaces. Quotes, pipes and `&&` have no special meaning; put such steps in a script and run the script.
- **Temporary copy without `--apply`.** The repository itself is not modified; the run works on a temporary copy that is deleted at the end.
- **No commits or pushes.** The tool never commits or pushes.
- **Size limits.** Editable files are read or written up to 1 MiB, the Ollama answer up to 10 MiB, and only the last 32 KiB of check output is put in the prompt.

## Not defended

- **Model-written code is executed.** The check command builds and tests the edited files with your permissions, also without `--apply`: the temporary copy protects the repository, not the machine. Use a container or a virtual machine when you do not trust the model or the repository.
- **The check command can write anywhere.** The editable list restricts only the model's edits, not the command run by `--check-cmd`.
- **Data sent to the model.** The end of the check output and the content of the editable files go to `--ollama-url`. Keep secrets out of both. With a remote URL, that data leaves your machine.
- **Report contents.** The report has the full content of every proposed edit.
