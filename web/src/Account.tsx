import { useState } from "react";
import { changePassword } from "./api";
import type * as auth from "./gen/auth";
import { PageHeader } from "./ui";
import { roleLabel } from "./format";
import { tr } from "./i18n";

export function Account({ user, onChanged }: { user: auth.User; onChanged: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg(null);
    try {
      await changePassword({ current, new: next });
      setCurrent("");
      setNext("");
      setMsg({ ok: true, text: tr("密码已修改，其他设备上的登录已失效。") });
      onChanged();
    } catch (err) {
      setMsg({ ok: false, text: (err as Error).message });
    }
  };

  return (
    <section className="page narrow">
      <PageHeader title={tr("我的账号")} meta={tr("{username}，角色：{p}", { username: user.username, p: roleLabel[user.role] ?? user.role })} />
      <form className="stack card card-pad" onSubmit={submit}>
        <h2>{tr("修改密码")}</h2>
        <label>
          <span>{tr("当前密码")}</span>
          <input type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" />
        </label>
        <label>
          <span>{tr("新密码（至少 8 个字符）")}</span>
          <input type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" />
        </label>
        {msg && (
          <p className={msg.ok ? "form-ok" : "form-error"} role="status">
            {msg.text}
          </p>
        )}
        <button className="primary" disabled={!current || !next}>
          {tr("修改密码")}
        </button>
      </form>
    </section>
  );
}
