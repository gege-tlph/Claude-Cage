# CPU 型号表

`third_party/lima/pkg/driver/qemu/cpuchoice/names.csv` 列出真实处理器报告过的型号名称，按厂商、显示 family、显示 model（同一种芯片设计）分组，记着每个名称出现过的步进、一个封装的逻辑处理器数和来源。Windows 上使用主机 CPU 的环境从与主机同一设计的名称中选一个显示给客机，规则见[环境身份 · CPU 型号](guest-identity.md#cpu-型号)。

## 来源

2026-12-17 的快照有 118 种芯片设计、2,337 个名称：Intel 59 种设计 1,520 个，AMD 59 种设计 817 个；按来源分 `lscpu` 1,619、`dmi` 327、`cpuid` 300、`public` 91。每种设计名称数的中位数是 11。名称少于 3 个的有 25 种，多是服务器、嵌入式芯片和 2026 年上市的芯片（Panther Lake、Wildcat Lake、Bartlett Lake、Ryzen AI 400、Strix Halo），公开记录还少，重新收集即可补上。

| 来源 | 内容 | 截止 | 许可与出处 |
| --- | --- | --- | --- |
| `cpuid` | [InstLatx64](https://github.com/InstLatx64/InstLatx64) 的 CPUID 记录：品牌字符串（CPUID 0x80000002–0x80000004）逐字节原文，含填充空格 | 持续更新 | 只取型号名称、编号这些事实 |
| `lscpu` | [linuxhw/LsCPU](https://github.com/linuxhw/LsCPU)：真实机器上 lscpu 的 Model name，内核读到的品牌字符串去掉首尾空格 | 2022-03 | CC BY 4.0，Linux Hardware Project，<https://linux-hardware.org> |
| `dmi` | [linuxhw/DMI](https://github.com/linuxhw/DMI)：dmidecode 处理器 Version，固件抄写的品牌字符串 | 2025-01 | CC BY 4.0，Linux Hardware Project，<https://linux-hardware.org> |
| `public` | `scripts/data/cpu-names-public.tsv`：GitHub 公开文件里与 family/model 写在一起的名称，来自 lscpu、/proc/cpuinfo、py-cpuinfo、Steam 系统信息、Java 崩溃日志、OSHI 系统信息（如 Minecraft 崩溃报告）和 Geekbench 结果（Geekbench 可能缩写名称，只收带 (R)/(TM) 的）；主要补 2023 年以后的芯片设计 | 收集日期见文件头 | 只取型号名称、编号和数量这些事实；每个名称记着报告它的仓库数和两个出处（仓库/路径@提交） |

`names-sources.json` 记下各来源的提交或文件哈希、收集日期、名称数和设计数。CC BY 4.0 要求的署名写在随程序分发的 `NOTICE` 中。

## 收录规则

- 每个名称都是处理器报告过的原文，不手写、不按规律推算。
- 只收能运行 Windows 虚拟机平台的芯片设计，即有二级地址转换（Intel Nehalem 起，不含 Dunnington 和 Silvermont 以前的 Atom；AMD family 10h 起）；名称必须含厂商名（Intel 或 AMD）。
- `dmi` 只收两台以上机器报告、读起来是该厂商完整品牌字符串的名称；是同一设计另一名称开头的（被截断的抄写）不收。
- `public` 只收两个以上仓库报告、读起来是该厂商完整品牌字符串的名称。虚拟机拿到主机处理器时报告的名称和设计照收。下载的文件只在内存中读取，收集缓存只存提取出的名称和编号。
- 固件常把同一型号写成别的样子（“w/” 写成 “with”、多加 “(TM)” 或空格）：只有固件报告的名称，型号编号之后的写法必须与同厂商处理器报告过的某个名称一致；同一设计中同一型号只留一种写法，优先处理器报告的，其次与该设计报告过的名称写法一致的，再次报告机器最多的。
- 不收：工程样品和占位名称（“Not Specified”、“To Be Filled By O.E.M.” 等）、含逗号或等号的名称（QEMU 参数语法）、超过 48 字节或非可打印 ASCII 的名称、没有处理器数的名称。
- 填充空格：同一设计的 CPUID 记录填充方式一致时按它补齐；没有 CPUID 记录时按固件记录一致的方式；都不一致时不补。
- 处理器数（一个封装的逻辑处理器数）：`cpuid`、`lscpu`、`dmi` 取最常见的报告值；`public` 中容器、虚拟机和 Java 的处理器上限只会让报告偏少，所以每个仓库按它报告的最大值计，取至少两个仓库报告过的最大值，没有时取最大值。几个来源都有的名称，取各报告中最常见的值。

## 更新

```sh
git clone --depth 1 --no-checkout https://github.com/InstLatx64/InstLatx64 <instlat>
git clone --depth 1 --no-checkout https://github.com/linuxhw/LsCPU <lscpu>
git clone --depth 1 --no-checkout https://github.com/linuxhw/DMI <dmi>
GH_TOKEN=$(gh auth token) python3 -I scripts/collect-cpu-names.py scripts/data/cpu-names-public.tsv [缓存目录]
python3 -I scripts/gen-cpu-names.py <instlat> <lscpu> <dmi> scripts/data/cpu-names-public.tsv \
    third_party/lima/pkg/driver/qemu/cpuchoice
python3 -I scripts/cpu-names.test.py
```

三个仓库只读 git 对象，不检出文件（其中有 Windows 不能检出的路径）。代码搜索的结果随时间变化，收集结果作为快照提交；生成一步只读快照和三个仓库的固定提交，结果可重复。新芯片上市后重新收集即可补上，`collect-cpu-names.py` 开头的设计列表需要随之加上新的 family/model。
