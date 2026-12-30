import FloatingNavigation from "./FloatingNavigation";
import Navigation from "./Navigation";
import type { NavigationData } from "./types";
import { useWindowDimensions } from "@/shared/hooks/useWindowDimensions";

interface NavigationMenuProps extends NavigationData {
  closeMenu?: () => void;
  isVisible?: boolean;
}

const NavigationMenu = ({ closeMenu, isVisible, ...navigation }: NavigationMenuProps) => {
  const { isPhone, isTablet } = useWindowDimensions();

  if (isPhone || isTablet) {
    return isVisible ? <FloatingNavigation {...navigation} closeMenu={closeMenu} /> : null;
  }

  return <Navigation {...navigation} />;
};

export default NavigationMenu;
