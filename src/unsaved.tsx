import { createContext, useContext, useEffect, useState } from "react";
import { useBlocker } from "react-router-dom";
import { App } from "antd";
import { useI18n } from "./i18n";
const Context = createContext<(dirty: boolean) => void>(() => {});
export function NavigationGuard({ children }: { children: React.ReactNode }) {
  const [dirty, setDirty] = useState(false);
  const { modal } = App.useApp();
  const { locale } = useI18n();
  const blocker = useBlocker(dirty);
  useEffect(() => {
    if (blocker.state !== "blocked") return;
    const dialog = modal.confirm({
      title: locale === "en-US" ? "Leave and discard unsaved changes?" : "放弃未保存的修改并离开？",
      onOk: () => blocker.proceed(),
      onCancel: () => blocker.reset(),
    });
    return () => dialog.destroy();
  }, [blocker, modal, locale]);
  return <Context.Provider value={setDirty}>{children}</Context.Provider>;
}
export function useUnsaved(dirty: boolean) {
  const set = useContext(Context);
  useEffect(() => {
    if (!dirty) return;
    set(true);
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => {
      window.removeEventListener("beforeunload", warn);
      set(false);
    };
  }, [dirty, set]);
}
