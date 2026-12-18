import { useEffect, useState } from "react";
import { tr } from "./i18n";

const CUSTOM = "\u0000custom";

/**
 * Picks a model: a dropdown of the endpoint's known models, plus a "type
 * another model" option for IDs that are not listed. (A plain input with a
 * datalist only suggests entries matching what is already typed, so once a
 * model is chosen the others disappear.)
 */
export function ModelSelect({
  models,
  value,
  onChange,
  disabled,
  label = tr("模型"),
  className,
}: {
  models: string[];
  value: string;
  onChange: (model: string) => void;
  disabled?: boolean;
  label?: string;
  className?: string;
}) {
  const known = models.includes(value);
  const [custom, setCustom] = useState(!known && value !== "");

  // Switch to the list when the value becomes a known model (e.g. the
  // endpoint changed and the caller picked its first model).
  useEffect(() => {
    if (models.includes(value)) setCustom(false);
    else if (value !== "" && models.length === 0) setCustom(true);
  }, [value, models]);

  if (custom || models.length === 0) {
    return (
      <span className={`model-select ${className ?? ""}`}>
        <input
          value={value}
          onChange={(e) => onChange(e.target.value)}
          disabled={disabled}
          placeholder={tr("输入模型 ID")}
          aria-label={label}
          spellCheck={false}
        />
        {models.length > 0 && !disabled && (
          <button
            type="button"
            className="link small"
            onClick={() => {
              setCustom(false);
              if (!models.includes(value)) onChange(models[0]);
            }}
          >
            {tr("从列表选择")}
          </button>
        )}
      </span>
    );
  }

  return (
    <span className={`model-select ${className ?? ""}`}>
      <select
        value={known ? value : ""}
        disabled={disabled}
        aria-label={label}
        onChange={(e) => {
          if (e.target.value === CUSTOM) {
            setCustom(true);
            onChange("");
          } else {
            onChange(e.target.value);
          }
        }}
      >
        {!known && <option value="">{tr("选择模型")}</option>}
        {models.map((m) => (
          <option key={m} value={m}>
            {m}
          </option>
        ))}
        <option value={CUSTOM}>{tr("其他模型（手动输入）…")}</option>
      </select>
    </span>
  );
}
