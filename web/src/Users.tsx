import { useEffect, useState } from "react";
import { createUser, deleteUser, listUsers, updateUser } from "./api";
import type * as auth from "./gen/auth";
import { PageHeader } from "./ui";
import { roleLabel } from "./format";
import { tr } from "./i18n";

const roles: auth.Role[] = ["admin", "operator", "scorer", "viewer"];
const roleHelp: Record<string, string> = {
  admin: tr("全部权限，包括模型端点、API Key 和用户管理"),
  operator: tr("发起任务、管理团队"),
  scorer: tr("评分（M3 上线前与只读相同）"),
  viewer: tr("只能查看"),
};

export function Users({ me }: { me: auth.User }) {
  const [users, setUsers] = useState<auth.User[]>([]);
  const [error, setError] = useState("");
  const [form, setForm] = useState({ username: "", password: "", role: "operator" as auth.Role });

  const load = () =>
    listUsers()
      .then(setUsers)
      .catch((e: Error) => setError(e.message));
  useEffect(() => {
    load();
  }, []);

  const act = async (f: () => Promise<unknown>) => {
    setError("");
    try {
      await f();
      await load();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  return (
    <section className="page narrow">
      <PageHeader title={tr("用户")} description={tr("管理可以登录这个平台的账号和权限。")} />
      {error && <p className="form-error" role="alert">{error}</p>}
      <div className="card table-card">
      <table className="users table">
        <thead>
          <tr>
            <th>{tr("用户名")}</th>
            <th>{tr("角色")}</th>
            <th>{tr("状态")}</th>
            <th>
              <span className="visually-hidden">{tr("操作")}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {users.map((u) => (
            <tr key={u.id} className={u.disabled ? "disabled" : ""}>
              <td>
                {u.username}
                {u.id === me.id && <span className="muted small">{tr("（你）")}</span>}
              </td>
              <td>
                <select value={u.role} onChange={(e) => act(() => updateUser(u.id, { role: e.target.value, disabled: u.disabled }))} aria-label={tr("{username} 的角色", { username: u.username })}>
                  {roles.map((r) => (
                    <option key={r} value={r}>
                      {roleLabel[r]}
                    </option>
                  ))}
                </select>
              </td>
              <td>{u.disabled ? tr("已停用") : tr("正常")}</td>
              <td className="actions">
                <button
                  className="link"
                  onClick={() => {
                    const pw = prompt(tr("为 {username} 设置新密码（至少 8 个字符）：", { username: u.username }));
                    if (pw) act(() => updateUser(u.id, { role: u.role, disabled: u.disabled, password: pw }));
                  }}
                >
                  {tr("重置密码")}
                </button>
                {u.id !== me.id && (
                  <>
                    <button className="link" onClick={() => act(() => updateUser(u.id, { role: u.role, disabled: !u.disabled }))}>
                      {u.disabled ? tr("启用") : tr("停用")}
                    </button>
                    <button className="link danger-link" onClick={() => confirm(tr("删除用户 {username}？", { username: u.username })) && act(() => deleteUser(u.id))}>
                      {tr("删除")}
                    </button>
                  </>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      </div>

      <form
        className="stack card card-pad"
        onSubmit={(e) => {
          e.preventDefault();
          act(async () => {
            await createUser(form);
            setForm({ username: "", password: "", role: "operator" });
          });
        }}
      >
        <h2>{tr("添加用户")}</h2>
        <div className="row">
          <label>
            <span>{tr("用户名")}</span>
            <input value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} autoComplete="off" />
          </label>
          <label>
            <span>{tr("初始密码")}</span>
            <input type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} autoComplete="new-password" />
          </label>
        </div>
        <label>
          <span>{tr("角色")}</span>
          <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}>
            {roles.map((r) => (
              <option key={r} value={r}>
                {tr("{p}：{p2}", { p: roleLabel[r], p2: roleHelp[r] })}
              </option>
            ))}
          </select>
        </label>
        <button className="primary" disabled={!form.username || !form.password}>
          {tr("添加用户")}
        </button>
      </form>
    </section>
  );
}
