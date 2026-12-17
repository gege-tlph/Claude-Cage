"""Tests for scripts/collect-cpu-names.py (report parsers) and
scripts/gen-cpu-names.py (which names a processor design keeps).

Usage: python -I scripts/cpu-names.test.py
"""
import collections
import importlib.util
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), HERE / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


collect = load("collect-cpu-names")
gen = load("gen-cpu-names")

LSCPU = """Architecture:                            x86_64
CPU op-mode(s):                          32-bit, 64-bit
CPU(s):                                  64
Vendor ID:                               AuthenticAMD
Model name:                              AMD EPYC 9124 16-Core Processor
CPU family:                              25
Model:                                   17
Thread(s) per core:                      2
Core(s) per socket:                      16
Socket(s):                               2
Stepping:                                1
Flags:                                   fpu vme de pse avx512f
"""

LSCPU_VM = """Architecture:            x86_64
CPU(s):                  4
Vendor ID:               GenuineIntel
Model name:              Intel(R) Core(TM) Ultra 7 155H
CPU family:              6
Model:                   170
Stepping:                4
Flags:                   fpu vme hypervisor
Hypervisor vendor:       KVM
"""

CPUINFO = "".join(
    f"""processor\t: {n}
vendor_id\t: GenuineIntel
cpu family\t: 6
model\t\t: 197
model name\t: Intel(R) Core(TM) Ultra 7 255H
stepping\t: 2
siblings\t: 16
flags\t\t: fpu vme de pse avx2

"""
    for n in range(3)
)

PYCPUINFO = """{"machine_info": {"cpu": {
    "arch_string_raw": "x86_64", "vendor_id_raw": "AuthenticAMD",
    "brand_raw": "AMD Ryzen AI 9 HX 370 w/ Radeon 890M",
    "count": 24, "family": 26, "model": 36, "stepping": 0,
    "flags": ["avx2", "avx512f"]}}}"""

STEAM = """Processor Information:
    CPU Vendor:  GenuineIntel
    CPU Brand:  Intel(R) Core(TM) Ultra 9 285K
    CPU Family:  0x6
    CPU Model:  0xc6
    CPU Stepping:  0x2
    CPU Type:  0x0
    Speed:  5700 MHz
    24 logical processors
    24 physical processors
"""


class Parsers(unittest.TestCase):
    def test_lscpu_counts_one_package(self):
        self.assertEqual(
            list(collect.reports(LSCPU)),
            [("AuthenticAMD", 25, 17, 1, 32, "AMD EPYC 9124 16-Core Processor", False)],
        )

    def test_lscpu_marks_virtual_machines(self):
        (report,) = collect.reports(LSCPU_VM)
        self.assertEqual(report[5], "Intel(R) Core(TM) Ultra 7 155H")
        self.assertTrue(report[6])

    def test_cpuinfo_one_report_per_processor_model(self):
        self.assertEqual(
            list(collect.reports(CPUINFO)),
            [("GenuineIntel", 6, 197, 2, 16, "Intel(R) Core(TM) Ultra 7 255H", False)],
        )

    def test_cpuinfo_without_siblings_counts_processors(self):
        text = CPUINFO.replace("siblings\t: 16\n", "")
        self.assertEqual(next(collect.reports(text))[4], 3)

    def test_pycpuinfo(self):
        self.assertEqual(
            list(collect.reports(PYCPUINFO)),
            [("AuthenticAMD", 26, 36, 0, 24, "AMD Ryzen AI 9 HX 370 w/ Radeon 890M", False)],
        )

    def test_steam(self):
        self.assertEqual(
            list(collect.reports(STEAM)),
            [("GenuineIntel", 6, 0xC6, 2, 24, "Intel(R) Core(TM) Ultra 9 285K", False)],
        )

    def test_escaped_text_inside_json(self):
        escaped = '{"cpu": "' + LSCPU.replace("\n", "\\n") + '"}'
        self.assertEqual(next(collect.reports(escaped))[5], "AMD EPYC 9124 16-Core Processor")

    def test_markdown_table_prefix(self):
        text = "\n".join("| " + line + " |" for line in LSCPU_VM.splitlines())
        self.assertEqual(next(collect.reports(text))[2], 170)

    def test_package_threads_ignore_limited_reports(self):
        self.assertEqual(collect.package_threads([20, 20, 1, 1, 0, 20]), 20)
        self.assertEqual(collect.package_threads([14, 14, 2, 2]), 14)
        self.assertEqual(collect.package_threads([8, 4]), 8)
        self.assertEqual(collect.package_threads([0]), 0)

    def test_vendor_from_name(self):
        self.assertEqual(collect.vendor_of(None, "AMD Ryzen 5 7600X 6-Core Processor"), "AuthenticAMD")
        self.assertEqual(collect.vendor_of("", "Intel(R) N100"), "GenuineIntel")
        self.assertIsNone(collect.vendor_of(None, "QEMU Virtual CPU version 2.5+"))


def record(sources, firmware=()):
    return {
        "raw": None,
        "firmware": collections.Counter(firmware),
        "steppings": {1},
        "threads": collections.Counter({16: 1}),
        "sources": set(sources),
    }


class Generator(unittest.TestCase):
    def test_display_family_and_model(self):
        self.assertEqual(gen.display(0x00A60F12), (25, 0x61, 2))
        self.assertEqual(gen.display(0x000906EA), (6, 0x9E, 0xA))
        self.assertEqual(gen.display(0x00C06C3), (6, 0xCC, 3))

    def test_firmware_names_must_be_whole_brand_strings(self):
        keep = ["AMD Ryzen 7 7840HS w/ Radeon 780M Graphics", "Intel(R) Core(TM) i5-4460 CPU @ 3.20GHz", "Intel(R) N100"]
        for name in keep:
            self.assertEqual(gen.firmware_name(gen.VENDORS[1] if "Intel" in name else gen.VENDORS[0], name), name)
        for vendor, name in [
            ("GenuineIntel", "Intel(R) Core(TM)2 Duo CPU"),
            ("GenuineIntel", "Intel(R) Core(TM) i5-2520M CPU @ 2.50GH"),
            ("GenuineIntel", "CPU Version"),
            ("AuthenticAMD", "Engineering Sample"),
        ]:
            self.assertEqual(gen.firmware_name(vendor, name), "", name)

    def test_one_name_per_model_prefers_reported_names(self):
        names = {
            "AMD Ryzen 7 7840H w/ Radeon 780M Graphics": record({"public"}),
            "AMD Ryzen 7 7840H with Radeon 780M Graphics": record({"dmi"}, {"x": 9}),
            "AMD Ryzen 7 7840H w/ Radeon(TM) 780M Graphics": record({"dmi"}, {"x": 3}),
            "AMD Ryzen 7 7840U w/ Radeon  780M Graphics": record({"dmi"}, {"x": 4}),
            "AMD Ryzen 7 7840U w/ Radeon 780M Graphics": record({"dmi"}, {"x": 2}),
        }
        shapes = {gen.suffix_shape(n) for n, r in names.items() if r["sources"] & gen.REPORTED}
        self.assertEqual(
            sorted(gen.one_per_model(names, shapes)),
            ["AMD Ryzen 7 7840H w/ Radeon 780M Graphics", "AMD Ryzen 7 7840U w/ Radeon 780M Graphics"],
        )

    def test_only_designs_that_can_host_guests(self):
        self.assertTrue(gen.hosts_guests("GenuineIntel", 6, 0x1A))
        self.assertTrue(gen.hosts_guests("GenuineIntel", 6, 0xC5))
        self.assertTrue(gen.hosts_guests("GenuineIntel", 18, 1))
        self.assertTrue(gen.hosts_guests("AuthenticAMD", 26, 0x44))
        self.assertFalse(gen.hosts_guests("GenuineIntel", 6, 0x17))
        self.assertFalse(gen.hosts_guests("GenuineIntel", 6, 0x1D))
        self.assertFalse(gen.hosts_guests("GenuineIntel", 15, 4))
        self.assertFalse(gen.hosts_guests("GenuineIntel", 270, 0xFF))
        self.assertFalse(gen.hosts_guests("AuthenticAMD", 15, 0x6B))

    def test_names_need_the_vendor(self):
        table = gen.Table()
        table.add("lscpu", "AuthenticAMD", 25, 0x61, 2, 12, "10/05")
        table.add("lscpu", "AuthenticAMD", 25, 0x61, 2, 12, "  Genuine Intel(R) CPU 0000 @ 1.00GHz")
        table.add("lscpu", "AuthenticAMD", 25, 0x61, 2, 12, "AMD Ryzen 5 7600X 6-Core Processor")
        self.assertEqual(list(table.rows[("AuthenticAMD", 25, 0x61)]), ["AMD Ryzen 5 7600X 6-Core Processor"])

    def test_padding_only_when_samples_agree(self):
        self.assertEqual(gen.padding_rule(["AMD Ryzen 5 7600X 6-Core Processor".ljust(47)]), ("right", 47))
        self.assertEqual(gen.padding_rule(["a".ljust(47), "b"]), (None, 0))
        self.assertEqual(gen.padding_rule(["13th Gen Intel(R) Core(TM) i5-13600K"]), (None, 0))

    def test_public_rows_need_two_repositories(self):
        import tempfile

        rows = [
            "# Collected 2026-12-17 by scripts/collect-cpu-names.py from public files on GitHub.",
            "vendor\tfamily\tmodel\tsteppings\tthreads\trepos\tname\texamples",
            "GenuineIntel\t6\t197\t2\t16\t3\tIntel(R) Core(TM) Ultra 7 255H\ta/b@c",
            "GenuineIntel\t6\t197\t2\t16\t1\tIntel(R) Core(TM) Ultra 5 225H\ta/b@c",
            "GenuineIntel\t6\t197\t2\t16\t5\tGenuine Intel(R) 0000\ta/b@c",
        ]
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "public.tsv"
            path.write_text("\n".join(rows) + "\n", encoding="utf-8")
            table = gen.Table()
            self.assertEqual(gen.read_public(table, path), "2026-12-17")
        self.assertEqual(list(table.rows[("GenuineIntel", 6, 197)]), ["Intel(R) Core(TM) Ultra 7 255H"])


if __name__ == "__main__":
    unittest.main()
