#!/usr/bin/python3
"""Name the guest's graphics card after the card that draws for it.

Mesa's driver for the guest's virtual GPU calls itself "Mesa" and
"virgl (<what the host's driver calls itself>)". Programs in the guest, and
through them the pages in its browsers, read the card's own name instead: the
vendor it belongs to and its model, without the layers between, written the
way that vendor's own Linux driver writes it. The display servers keep the
driver's names, so what they do for a driver stays as it is.

Programs drawing through GLX also go without its frame counters
(GLX_OML_sync_control, GLX_SGI_video_sync). On Xwayland those count a copied
frame on a fixed timer of about 17 ms, so a program that paces its frames by
them, as Chromium does, stays near 55 frames a second whatever the display's
refresh rate. Without them it paces by the display's mode.

The guest's Chromium-based programs (its browsers and Claude Desktop) report
OpenGL 4.5 on such a card where its driver makes a core profile of 4.3 or
newer (browser_gl): one version whichever way the host draws for it, with
host-visible memory (4.6) or without (4.3 to 4.5), so that what pages read of
the card stays the same from one start to the next. Mesa's version variables
do it, in the environment of those programs only; every start asks the card
again and writes them down for the places that start the programs
(/run/gpu-display/browser-gl.env).

  gpu-names.py              print Mesa's configuration file for this guest
  gpu-names.py browser-gl   print the variables for the Chromium-based
                            programs, one NAME=VALUE a line

Prints nothing where the guest has no such card. Exits 1 when the card could
not be asked: the configuration file in place then stays, and the
Chromium-based programs report the version they have.
"""
import os
import re
import sys
from xml.sax.saxutils import quoteattr

# The programs that keep the driver's own names.
DISPLAY_SERVERS = ('sway', 'Xwayland')

# GLX's frame counters, hidden from every program.
GLX_HIDDEN = '-GLX_OML_sync_control -GLX_SGI_video_sync'

VENDORS = (
    (r'nvidia|geforce|quadro', 'NVIDIA Corporation'),
    (r'intel', 'Intel'),
    (r'amd|radeon', 'AMD'),
    (r'apple', 'Apple'),
    (r'qualcomm|adreno', 'Qualcomm'),
    (r'microsoft', 'Microsoft Corporation'),
)


def card(renderer):
    """The card's model in the virtual GPU driver's renderer name, or None for another driver's."""
    match = re.fullmatch(r'virgl \((.*)\)', renderer.strip())
    if not match:
        return None
    name = match.group(1).strip()
    # The driver cuts a long name and ends it with "...": a closing
    # parenthesis may then be missing.
    if name.endswith('...'):
        name = name[:-3].rstrip()
    # Windows draws through Direct3D 12 or through zink on Vulkan (whose own
    # name adds the Vulkan driver's in parentheses), macOS through ANGLE.
    match = re.fullmatch(r'D3D12 \((.*?)\)?', name)
    if match:
        name = match.group(1).strip()
    match = re.fullmatch(r'zink Vulkan [\d.]+\((.*?)\)?', name)
    if match:
        name = re.sub(r'\s*\([^()]*\)?$', '', match.group(1)).strip()
    # Cage names zink's card the way D3D12 does.
    match = re.fullmatch(r'zink \((.*?)\)?', name)
    if match:
        name = match.group(1).strip()
    match = re.fullmatch(r'ANGLE \((.*)\)', name)
    if match:
        parts = [part.strip() for part in match.group(1).split(',')]
        if len(parts) >= 2:
            name = parts[1]
        name = re.sub(r'^ANGLE \w+ Renderer:\s*', '', name)
    name = re.sub(r'^Mesa\s+', '', name)
    return name or None


# NVIDIA's Linux driver ends the model with the bus and the processor's
# instruction set; the guest is a PCI Express machine with SSE2.
NVIDIA_SUFFIX = '/PCIe/SSE2'


def vendor(name):
    for pattern, known in VENDORS:
        if re.search(r'(?i)\b(?:%s)' % pattern, name):
            return known
    return name.split()[0]


def renderer(name):
    """The card's model as its vendor's Linux driver writes it.

    Only what a rule can tell from the model itself: NVIDIA's suffix, and
    AMD's names without trademark signs and with the company first. What
    Intel's and AMD's drivers add from their own tables (a platform or chip
    name) is not known here and is left out.
    """
    maker = vendor(name)
    if maker == 'NVIDIA Corporation':
        return name + NVIDIA_SUFFIX
    if maker == 'AMD':
        plain = ' '.join(re.sub(r'(?i)\s*\((?:TM|R)\)|\s+TM\b', ' ', name).split())
        return plain if plain.startswith('AMD ') else 'AMD ' + plain
    return name


def configuration(driver_vendor, driver_renderer):
    """Mesa's configuration file, or '' where there is nothing to rename."""
    name = card(driver_renderer)
    if name is None:
        return ''
    option = lambda key, value: f'      <option name="{key}" value={quoteattr(value)}/>\n'
    names = lambda v, r: option('force_gl_vendor', v) + option('force_gl_renderer', r)
    text = '<?xml version="1.0" standalone="yes"?>\n<!-- Written by gpu-names at every start. -->\n<driconf>\n  <device driver="virtio_gpu">\n'
    text += ('    <application name="Default">\n' + names(vendor(name), renderer(name))
             + option('glx_extension_override', GLX_HIDDEN) + '    </application>\n')
    for program in DISPLAY_SERVERS:
        text += f'    <application name="{program}" executable="{program}">\n' + names(driver_vendor, driver_renderer) + '    </application>\n'
    return text + '  </device>\n</driconf>\n'


# The OpenGL version the Chromium-based programs report on the virtual GPU,
# and the core profile its driver must reach without help for them to. At 4.3
# all the driver lacks for 4.5 is GL_ARB_buffer_storage. A driver that makes
# 4.6 (the host's memory mapped into the guest) reports 4.5 to them as well:
# the host chooses that way of drawing again at every start, and a page reads
# the version in the card's name. Below 4.3 (a host that draws through
# Direct3D 12 gives 4.2) more than that is missing, and the programs report
# the version they have.
BROWSER_GL = (4, 5)
BROWSER_GL_FROM = (4, 3)

# The core profiles asked for, newest first.
CORE_PROFILES = ((4, 6), (4, 5), (4, 4), (4, 3), (4, 2), (4, 1), (4, 0), (3, 3), (3, 2))

# Mesa's variables that change the version a context reports.
MESA_VERSION_VARIABLES = ('MESA_GL_VERSION_OVERRIDE', 'MESA_GLSL_VERSION_OVERRIDE', 'MESA_GLES_VERSION_OVERRIDE')


def browser_gl(driver_renderer, core):
    """Mesa's variables for the Chromium-based programs, as {name: value}: on
    the virtual GPU whose driver, under the renderer name it gives itself,
    makes the core profile CORE ((major, minor)) of BROWSER_GL_FROM or newer,
    BROWSER_GL with its shading language; {} for another driver, an older
    profile or none known."""
    if card(driver_renderer) is None or not core or not BROWSER_GL_FROM <= tuple(core):
        return {}
    major, minor = BROWSER_GL
    return {'MESA_GL_VERSION_OVERRIDE': f'{major}.{minor}', 'MESA_GLSL_VERSION_OVERRIDE': f'{major}{minor}0'}


def driver(core=False):
    """What the driver says of itself, whatever a configuration file or Mesa's
    variables say: (vendor, renderer, newest core profile), or None without a
    card. The profile is (major, minor), or None when the driver makes none
    or CORE did not ask for it."""
    import ctypes
    import glob
    import tempfile
    if not glob.glob('/dev/dri/renderD*'):
        return None
    with tempfile.TemporaryDirectory() as empty:
        # Mesa reads its configuration when the display is set up, and its
        # variables when a context is made.
        os.environ['DRIRC_CONFIGDIR'] = empty
        for key in ('force_gl_vendor', 'force_gl_renderer', *MESA_VERSION_VARIABLES):
            os.environ.pop(key, None)
        egl = ctypes.CDLL('libEGL.so.1')
        gl = ctypes.CDLL('libGLESv2.so.2')
        pointer = ctypes.c_void_p
        egl.eglGetPlatformDisplay.restype = pointer
        egl.eglGetPlatformDisplay.argtypes = [ctypes.c_uint, pointer, pointer]
        egl.eglInitialize.argtypes = [pointer] * 3
        egl.eglChooseConfig.argtypes = [pointer, pointer, pointer, ctypes.c_int, pointer]
        egl.eglCreateContext.restype = pointer
        egl.eglCreateContext.argtypes = [pointer] * 4
        egl.eglMakeCurrent.argtypes = [pointer] * 4
        egl.eglDestroyContext.argtypes = [pointer] * 2
        egl.eglBindAPI.argtypes = [ctypes.c_uint]
        egl.eglTerminate.argtypes = [pointer]
        gl.glGetString.restype = ctypes.c_char_p
        display = egl.eglGetPlatformDisplay(0x31DD, None, None)  # EGL_PLATFORM_SURFACELESS_MESA
        if not display or not egl.eglInitialize(display, None, None):
            raise RuntimeError('EGL has no display')
        try:
            egl.eglBindAPI(0x30A0)  # EGL_OPENGL_ES_API
            # Nothing is drawn: a display without surfaces may list no
            # configuration, and Mesa makes a context without one.
            config, count = pointer(), ctypes.c_int()
            attributes = (ctypes.c_int * 5)(0x3033, 0x0001, 0x3040, 0x0004, 0x3038)  # EGL_SURFACE_TYPE: EGL_PBUFFER_BIT, EGL_RENDERABLE_TYPE: EGL_OPENGL_ES2_BIT
            if not egl.eglChooseConfig(display, attributes, ctypes.byref(config), 1, ctypes.byref(count)) or count.value < 1:
                config = None
            context = egl.eglCreateContext(display, config, None, (ctypes.c_int * 3)(0x3098, 2, 0x3038))  # EGL_CONTEXT_CLIENT_VERSION
            if not context or not egl.eglMakeCurrent(display, None, None, context):
                raise RuntimeError('EGL gave no context')
            read = lambda key: (gl.glGetString(key) or b'').decode('utf-8', 'replace')
            vendor, renderer = read(0x1F00), read(0x1F01)  # GL_VENDOR, GL_RENDERER
            return vendor, renderer, core_profile(egl, display) if core else None
        finally:
            egl.eglMakeCurrent(display, None, None, None)
            egl.eglTerminate(display)


def core_profile(egl, display):
    """The newest of CORE_PROFILES the display makes a desktop OpenGL context for, or None."""
    import ctypes
    if not egl.eglBindAPI(0x30A2):  # EGL_OPENGL_API
        return None
    try:
        for major, minor in CORE_PROFILES:
            # EGL_CONTEXT_MAJOR_VERSION, EGL_CONTEXT_MINOR_VERSION,
            # EGL_CONTEXT_OPENGL_PROFILE_MASK: EGL_CONTEXT_OPENGL_CORE_PROFILE_BIT
            attributes = (ctypes.c_int * 7)(0x3098, major, 0x30FB, minor, 0x30FD, 0x1, 0x3038)
            context = egl.eglCreateContext(display, None, None, attributes)
            if context:
                egl.eglDestroyContext(display, context)
                return major, minor
        return None
    finally:
        egl.eglBindAPI(0x30A0)  # EGL_OPENGL_ES_API, the caller's


def main(arguments):
    if arguments not in ([], ['browser-gl']):
        print('usage: gpu-names [browser-gl]', file=sys.stderr)
        return 2
    try:
        found = driver(core=bool(arguments))
    except Exception as error:
        print(f'gpu-names: {error}', file=sys.stderr)
        return 1
    if found and found[1]:
        vendor, renderer, core = found
        if arguments:
            sys.stdout.write(''.join(f'{name}={value}\n' for name, value in browser_gl(renderer, core).items()))
        else:
            sys.stdout.write(configuration(vendor, renderer))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
