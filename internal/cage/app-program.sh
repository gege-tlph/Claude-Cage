# app_program MODE WHERE PROGRAM, for the workbench's linux-app-install.sh
# and linux-app-desktop.sh: the program a plugin desktop application runs,
# found by app-program.py. The finder comes packed in app_program_packed
# (AppProgramScript): the opener's whole script travels on one command
# line, and nothing of the finder stays in the environment.
app_program() {
  # shellcheck disable=SC2154 # app_program_packed: AppProgramScript
  python3 -I -c 'import base64,sys,zlib;exec(zlib.decompress(base64.b64decode(sys.argv.pop(1))))' "$app_program_packed" "$@"
}
