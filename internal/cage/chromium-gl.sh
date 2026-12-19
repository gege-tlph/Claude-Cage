# The OpenGL version Chromium reports: Mesa's variables that gpu-names settled
# at this start of the environment. Without the file Chromium reports the
# version it has. Sourced by /usr/bin/chromium (sh) before it starts Chromium.
# shellcheck disable=SC2013
for gl_variable in $(grep -sxE 'MESA_(GL|GLSL)_VERSION_OVERRIDE=[0-9.]+' /run/gpu-display/browser-gl.env); do
  export "${gl_variable?}"
done
unset gl_variable
