import { InlineSelect } from "./inline-select";
import React from "react";
import { Globe2, LoaderCircle } from "lucide-react";
import { canonicalExitPolicy } from "./safety-state.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { usePrivacyMask } from "./privacy-mask.mjs";
import { Fold } from "./fold";

const countries =
  "US GB CA DE FR NL SE FI IE CH AU NZ JP SG KR HK MO TW IN BR".split(" ");
const regionNamesCache = new Map();
function regionName(code, locale) {
  let formatter = regionNamesCache.get(locale);
  if (!formatter) {
    try {
      formatter = new Intl.DisplayNames([locale], { type: "region" });
    } catch {
      formatter = new Intl.DisplayNames(["zh-CN"], { type: "region" });
    }
    regionNamesCache.set(locale, formatter);
  }
  try {
    return formatter.of(code) || code;
  } catch {
    return code;
  }
}

export function ExitPolicyFields({
  value,
  onChange,
  observation,
  onProbe,
  busy,
  probing,
}) {
  const tr = useTranslation();
  // The mask hides the measured address, not the place (12-08).
  const masked = usePrivacyMask();
  const policy = { ...canonicalExitPolicy(), ...value };
  const update = (key, next) => onChange({ ...policy, [key]: next });
  const bind = () =>
    onChange(
      policy.mode === "static"
        ? { ...policy, ip: observation.ip }
        : {
            ...policy,
            country_code: observation.country_code || "",
            ...(policy.scope === "city" || policy.scope === "region"
              ? {
                  region: observation.region || "",
                  ...(policy.scope === "city" ? { city: observation.city || "" } : {}),
                }
              : {}),
          },
    );
  return (
    <>
      <div className="section-title">
        <h3>{tr("IP 变化规则")}</h3>
      </div>
      <label className="toggle-row">
        <span>
          <strong>{tr("静态 IP")}</strong>
        </span>
        <input
          type="checkbox"
          role="switch"
          checked={policy.mode === "static"}
          onChange={(e) =>
            update("mode", e.target.checked ? "static" : "dynamic")
          }
        />
      </label>
      {policy.mode === "static" ? (
        <label>
          {tr("绑定的 IPv4 地址")}
          <input
            value={policy.ip}
            placeholder={tr("首次使用此节点时自动检测并绑定")}
            spellCheck="false"
            onChange={(e) => update("ip", e.target.value)}
          />
        </label>
      ) : (
        <>
          <label>
            {tr("动态 IP 的允许范围")}
            <InlineSelect
              aria-label={tr("动态 IP 的允许范围")}
              value={policy.scope}
              onValueChange={(next) => update("scope", next)}
            >
              <option value="city">{tr("同一城市")}</option>
              <option value="region">{tr("同一州／省")}</option>
              <option value="country">{tr("同一国家／地区")}</option>
              <option value="any">{tr("不限地区（中国大陆除外）")}</option>
            </InlineSelect>
          </label>
          {policy.scope !== "any" && (
            <>
              <label>
                {tr("允许的国家／地区代码")}
                <InlineSelect editable
                  aria-label={tr("允许的国家／地区代码")}
                  value={policy.country_code}
                  onValueChange={(next) =>
                    update("country_code", next.toUpperCase())
                  }
                  placeholder={tr("例如 US；留空则在首次保存时绑定")}
                  maxLength={2}
                  spellCheck="false"
                >
                  {countries.map((code) => (
                    <option key={code} value={code}>
                      {regionName(code, activeInterfaceLanguage())}
                    </option>
                  ))}
                </InlineSelect>
              </label>
              {(policy.scope === "city" || policy.scope === "region") && (
                <div className="field-row">
                  <label>
                    {tr("所属州／省")}
                    <input
                      value={policy.region}
                      onChange={(e) => update("region", e.target.value)}
                      placeholder={tr("例如 California")}
                    />
                  </label>
                  {policy.scope === "city" && (
                    <label>
                      {tr("允许的城市")}
                      <input
                        value={policy.city}
                        onChange={(e) => update("city", e.target.value)}
                        placeholder={tr("例如 Los Angeles")}
                      />
                    </label>
                  )}
                </div>
              )}
            </>
          )}
        </>
      )}
      <div className="probe-line">
        {/* The page's own 「检测出口」 probes; without onProbe there is no second button. */}
        {onProbe && <button disabled={busy} onClick={onProbe}>
          {probing ? (
            <LoaderCircle size={15} className="spin" />
          ) : (
            <Globe2 size={15} />
          )}
          {tr("检测出口")}
        </button>}
        <button
          disabled={
            busy ||
            !observation ||
            (policy.mode === "dynamic" && policy.scope === "any")
          }
          onClick={bind}
        >
          {tr("用检测结果填写")}
        </button>
      </div>
      <Fold open={Boolean(observation)}>{observation && (
        <div className="exit-observation">
          <strong>
            {observation.country} · {observation.region} · {observation.city}
          </strong>
          {masked ? <small>{tr("IP 已隐藏")}</small> : <code>{observation.ip}</code>}
          <small>
            {observation.country_code} ·{" "}
            {new Date(observation.checked_at).toLocaleTimeString(activeInterfaceLanguage())}
          </small>
        </div>
      )}</Fold>
    </>
  );
}
