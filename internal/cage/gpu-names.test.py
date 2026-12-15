import importlib.util
from pathlib import Path
import unittest
import xml.etree.ElementTree as ET

spec = importlib.util.spec_from_file_location('gpu_names', Path(__file__).with_name('gpu-names.py'))
gn = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gn)


class CardTest(unittest.TestCase):
    def test_windows_host(self):
        self.assertEqual(gn.card('virgl (D3D12 (NVIDIA GeForce RTX 4070 Laptop GPU))'), 'NVIDIA GeForce RTX 4070 Laptop GPU')
        self.assertEqual(gn.card('virgl (D3D12 (Intel(R) UHD Graphics 620))'), 'Intel(R) UHD Graphics 620')
        self.assertEqual(gn.card('virgl (D3D12 (AMD Radeon(TM) Graphics))'), 'AMD Radeon(TM) Graphics')

    def test_windows_host_on_zink(self):
        self.assertEqual(gn.card('virgl (zink Vulkan 1.4(NVIDIA GeForce RTX 4070 Laptop GPU (NVIDIA_PROPRIETARY)))'), 'NVIDIA GeForce RTX 4070 Laptop GPU')
        self.assertEqual(gn.card('virgl (zink Vulkan 1.3(Intel(R) Iris(R) Xe Graphics (Intel Corporation)))'), 'Intel(R) Iris(R) Xe Graphics')
        self.assertEqual(gn.card('virgl (zink Vulkan 1.3(AMD Radeon(TM) Graphics (AMD proprietary driver)))'), 'AMD Radeon(TM) Graphics')

    def test_a_cut_name(self):
        # What the guest's driver reads on this host: 63 characters at most.
        self.assertEqual(gn.card('virgl (zink Vulkan 1.4(NVIDIA GeForce RTX 4070 Laptop GPU (...)'), 'NVIDIA GeForce RTX 4070 Laptop GPU')
        self.assertEqual(gn.card('virgl (zink Vulkan 1.4(NVIDIA GeForce RTX 4070 Laptop GPU (NVIDI...)'), 'NVIDIA GeForce RTX 4070 Laptop GPU')
        self.assertEqual(gn.card('virgl (D3D12 (NVIDIA GeForce RTX 2080 Super with Max-Q Desig...)'), 'NVIDIA GeForce RTX 2080 Super with Max-Q Desig')
        self.assertEqual(gn.card('virgl (zink Vulkan 1.4(Intel(R) Iris(R) Xe Gra...)'), 'Intel(R) Iris(R) Xe Gra')

    def test_cage_names_the_zink_card(self):
        # What the guest read with force_gl_renderer set on the host.
        self.assertEqual(gn.card('virgl (zink (NVIDIA GeForce RTX 3050 Ti Laptop GPU))'), 'NVIDIA GeForce RTX 3050 Ti Laptop GPU')
        self.assertEqual(gn.card('virgl (zink (AMD Radeon(TM) Graphics))'), 'AMD Radeon(TM) Graphics')
        self.assertEqual(gn.card('virgl (zink (NVIDIA GeForce GTX 1650 Ti with Max-Q Design))'), 'NVIDIA GeForce GTX 1650 Ti with Max-Q Design')

    def test_other_hosts(self):
        self.assertEqual(gn.card('virgl (Mesa Intel(R) Xe Graphics (TGL GT2))'), 'Intel(R) Xe Graphics (TGL GT2)')
        self.assertEqual(gn.card('virgl (ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version))'), 'Apple M2')
        self.assertEqual(gn.card('virgl (ANGLE (Apple, Apple M1 Pro, OpenGL 4.1 Metal))'), 'Apple M1 Pro')

    def test_another_driver_keeps_its_names(self):
        for renderer in ('llvmpipe (LLVM 19.1.7, 256 bits)', 'Mesa Intel(R) UHD Graphics 620 (KBL GT2)', '', 'virgl', 'virgl ()'):
            self.assertIsNone(gn.card(renderer), renderer)
            self.assertEqual(gn.configuration('Mesa', renderer), '')


class VendorTest(unittest.TestCase):
    def test_known_vendors(self):
        for name, vendor in (('NVIDIA GeForce RTX 4070 Laptop GPU', 'NVIDIA Corporation'), ('GeForce GTX 1650', 'NVIDIA Corporation'),
                             ('Intel(R) UHD Graphics 620', 'Intel'), ('AMD Radeon(TM) Graphics', 'AMD'), ('Radeon RX 580 Series', 'AMD'),
                             ('Apple M2', 'Apple'), ('Qualcomm(R) Adreno(TM) 690 GPU', 'Qualcomm'), ('Microsoft Basic Render Driver', 'Microsoft Corporation')):
            self.assertEqual(gn.vendor(name), vendor, name)

    def test_unknown_vendor_is_the_first_word(self):
        self.assertEqual(gn.vendor('Matrox G200'), 'Matrox')
        self.assertEqual(gn.vendor('Parallels Display Adapter'), 'Parallels')


class RendererTest(unittest.TestCase):
    def test_only_an_nvidia_card_gets_the_suffix(self):
        self.assertEqual(gn.renderer('NVIDIA GeForce RTX 4070 Laptop GPU'), 'NVIDIA GeForce RTX 4070 Laptop GPU/PCIe/SSE2')
        self.assertEqual(gn.renderer('GeForce GTX 1650'), 'GeForce GTX 1650/PCIe/SSE2')
        for name in ('Intel(R) UHD Graphics 620', 'Intel(R) Arc(TM) A770 Graphics', 'Apple M2', 'Microsoft Basic Render Driver'):
            self.assertEqual(gn.renderer(name), name)

    def test_an_amd_card_has_no_trademark_signs_and_the_company_first(self):
        for name, want in (('AMD Radeon(TM) Graphics', 'AMD Radeon Graphics'), ('AMD Radeon (TM) Graphics', 'AMD Radeon Graphics'),
                           ('AMD Radeon TM Graphics', 'AMD Radeon Graphics'), ('AMD Radeon(TM) 680M', 'AMD Radeon 680M'),
                           ('Radeon RX 580 Series', 'AMD Radeon RX 580 Series'), ('AMD Radeon RX 6600', 'AMD Radeon RX 6600'),
                           ('AMD Radeon RX 7900 XT', 'AMD Radeon RX 7900 XT'), ('Radeon(TM) RX 460 Graphics', 'AMD Radeon RX 460 Graphics')):
            self.assertEqual(gn.renderer(name), want, name)


class ConfigurationTest(unittest.TestCase):
    def names(self, text, program=None):
        device = ET.fromstring(text).find('device')
        self.assertEqual(device.get('driver'), 'virtio_gpu')
        for application in device.findall('application'):
            if application.get('executable') == program:
                return {option.get('name'): option.get('value') for option in application.findall('option')}

    def test_programs_get_the_card_and_display_servers_the_driver(self):
        driver = 'virgl (D3D12 (NVIDIA GeForce RTX 4070 Laptop GPU))'
        text = gn.configuration('Mesa', driver)
        self.assertEqual(self.names(text), {'force_gl_vendor': 'NVIDIA Corporation', 'force_gl_renderer': 'NVIDIA GeForce RTX 4070 Laptop GPU/PCIe/SSE2',
                                            'glx_extension_override': '-GLX_OML_sync_control -GLX_SGI_video_sync'})
        for program in ('sway', 'Xwayland'):
            self.assertEqual(self.names(text, program), {'force_gl_vendor': 'Mesa', 'force_gl_renderer': driver})
        self.assertNotIn('Mesa', self.names(text).values())

    def test_glx_frame_counters_are_hidden(self):
        text = gn.configuration('Mesa', 'virgl (zink (NVIDIA GeForce RTX 4070 Laptop GPU))')
        hidden = self.names(text)['glx_extension_override'].split()
        self.assertEqual(sorted(hidden), ['-GLX_OML_sync_control', '-GLX_SGI_video_sync'])
        # Nothing is written, and nothing hidden, without a card.
        self.assertEqual(gn.configuration('Mesa', 'llvmpipe (LLVM 19.1.7, 256 bits)'), '')

    def test_the_default_comes_first(self):
        # Mesa takes the last match: a display server's own names must follow the default.
        applications = ET.fromstring(gn.configuration('Mesa', 'virgl (D3D12 (AMD Radeon(TM) Graphics))')).find('device').findall('application')
        self.assertEqual([a.get('executable') for a in applications], [None, 'sway', 'Xwayland'])

    def test_names_are_escaped(self):
        text = gn.configuration('Mesa', 'virgl (D3D12 (A&B "Fast" <1>))')
        self.assertEqual(self.names(text)['force_gl_renderer'], 'A&B "Fast" <1>')
        self.assertEqual(self.names(text, 'sway')['force_gl_renderer'], 'virgl (D3D12 (A&B "Fast" <1>))')


if __name__ == '__main__':
    unittest.main()
