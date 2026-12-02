import { type ReactNode } from "react";

import PreferenceModal, { type PreferenceOption } from "./PreferenceModal";
import { type Theme } from "./types";
import { ThemeDark, ThemeLight, ThemeSystem } from "@/shared/assets/icons";

interface ThemeSwitcherProps {
  onClickDone: () => void;
  theme: Theme;
  setTheme: (theme: Theme) => void;
}

// The icon of an option shows in the theme of that option. The icon of
// "System" shows in the theme that is selected now.
const themeIcon = (dataTheme: Theme, icon: ReactNode) => (
  <div className="rounded-lg bg-surface-5 p-[6px]" data-theme={dataTheme}>
    {icon}
  </div>
);

const ThemeSwitcher = ({ onClickDone, theme, setTheme }: ThemeSwitcherProps) => {
  const options: PreferenceOption<Theme>[] = [
    {
      value: "system",
      text: "System",
      prefixIcon: themeIcon(theme, <ThemeSystem className="text-text-primary-70" />),
      testId: "theme-system-option",
    },
    {
      value: "light",
      text: "Light",
      prefixIcon: themeIcon("light", <ThemeLight className="text-text-primary-70" />),
      testId: "theme-light-option",
    },
    {
      value: "dark",
      text: "Dark",
      prefixIcon: themeIcon("dark", <ThemeDark className="text-text-primary-70" />),
      testId: "theme-dark-option",
    },
  ];

  return (
    <PreferenceModal title="Theme" options={options} value={theme} onChange={setTheme} onClickDone={onClickDone} />
  );
};

export default ThemeSwitcher;
