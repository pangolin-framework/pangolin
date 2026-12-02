import React from 'react';
import DocsVersionDropdownNavbarItem from '@theme-original/NavbarItem/DocsVersionDropdownNavbarItem';
import {translate} from '@docusaurus/Translate';

export default function DocsVersionDropdownNavbarItemWrapper(props) {
  const {dropdownItemsAfter = [], ...rest} = props;
  const translatedAfter = dropdownItemsAfter.map(item =>
    item?.to === '/versions'
      ? {
          ...item,
          label: translate({
            id: 'theme.navbar.versionsDropdown.allVersions',
            message: item.label || '所有文件版本',
          }),
        }
      : item,
  );
  return <DocsVersionDropdownNavbarItem {...rest} dropdownItemsAfter={translatedAfter} />;
}
