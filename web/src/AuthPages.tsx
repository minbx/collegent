import { useState } from "react";
import { login, setup } from "./api";
import type * as auth from "./gen/auth";
import { tr } from "./i18n";
import { LangSelect } from "./i18n/node";

function Brand() {
  return (
    <div className="brand">
      <span>Collegent</span>
    </div>
  );
}

export function Login({ onDone }: { onDone: (u: auth.User) => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const s = await login({ username, password });
      if (s.user) onDone(s.user);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-page">
      <div className="auth-lang">
        <LangSelect />
      </div>
      <form className="auth-card card card-pad" onSubmit={submit}>
        <Brand />
        <h1>{tr("登录")}</h1>
        <label>
          <span>{tr("用户名")}</span>
          <input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" autoFocus />
        </label>
        <label>
          <span>{tr("密码")}</span>
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
        </label>
        {error && <p className="form-error" role="alert">{error}</p>}
        <button className="primary" disabled={busy || !username || !password}>
          {busy ? tr("正在登录…") : tr("登录")}
        </button>
        <p className="muted small">{tr("没有账号？请联系管理员创建。")}</p>
      </form>
    </div>
  );
}

export function Setup({ onDone }: { onDone: (u: auth.User) => void }) {
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (password !== confirm) {
      setError(tr("两次输入的密码不一致"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const s = await setup({ token, username, password });
      if (s.user) onDone(s.user);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-page">
      <div className="auth-lang">
        <LangSelect />
      </div>
      <form className="auth-card card card-pad" onSubmit={submit}>
        <Brand />
        <h1>{tr("创建管理员账号")}</h1>
        <p className="muted">
          {tr("这是第一次启动。为防止局域网里的其他人抢先创建管理员，需要先填写服务器日志里的初始化口令：")}
        </p>
        <pre className="cmd">docker compose logs server | grep setup_token</pre>
        <label>
          <span>{tr("初始化口令")}</span>
          <input value={token} onChange={(e) => setToken(e.target.value)} spellCheck={false} autoFocus />
        </label>
        <label>
          <span>{tr("用户名")}</span>
          <input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
        </label>
        <label>
          <span>{tr("密码（至少 8 个字符）")}</span>
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
        </label>
        <label>
          <span>{tr("再次输入密码")}</span>
          <input type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" />
        </label>
        {error && <p className="form-error" role="alert">{error}</p>}
        <button className="primary" disabled={busy || !token || !username || !password}>
          {busy ? tr("正在创建…") : tr("创建并登录")}
        </button>
      </form>
    </div>
  );
}
