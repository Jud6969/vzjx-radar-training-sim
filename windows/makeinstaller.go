// windows/makeinstaller.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"unicode"
)

type InstallFile struct {
	Source  string
	Id      string
	KeyPath bool
}

type Release struct {
	Version   string
	FontFiles []InstallFile
}

func getLatestGitTag() string {
	cmd := exec.Command("git", "describe", "--tags", "--abbrev=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		panic(err)
	}
	return strings.TrimSpace(out.String())
}

// wixVersion converts a git tag like "v0.14.4" or "v0.14.4-beta2" into a
// WiX-compatible four-field version. Beta N of X.Y.Z uses N as the fourth
// field; the final X.Y.Z uses one more than the highest beta number that
// was ever tagged for X.Y.Z (or 1 if none were).
func wixVersion(tag string) string {
	re := regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-(?:beta|test)(\d+))?$`)
	m := re.FindStringSubmatch(tag)
	if m == nil {
		panic("unexpected tag format: " + tag)
	}
	if m[4] != "" {
		return fmt.Sprintf("%s.%s.%s.%s", m[1], m[2], m[3], m[4])
	}
	return fmt.Sprintf("%s.%s.%s.%d", m[1], m[2], m[3], maxBetaNumber(m[1], m[2], m[3])+1)
}

// maxBetaNumber returns the highest N such that a tag vX.Y.Z-betaN exists in
// the repo, or 0 if none do.
func maxBetaNumber(x, y, z string) int {
	prefix := fmt.Sprintf("v%s.%s.%s-beta", x, y, z)
	cmd := exec.Command("git", "tag", "-l", prefix+"*")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		panic(err)
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `(\d+)$`)
	max := 0
	for line := range strings.SplitSeq(out.String(), "\n") {
		m := re.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err == nil && n > max {
			max = n
		}
	}
	return max
}

func main() {
	tag := getLatestGitTag()

	var r Release
	r.Version = wixVersion(tag)

	initFiles := func(globs ...string) []InstallFile {
		var files []InstallFile

		for _, glob := range globs {
			matches, err := filepath.Glob(glob)
			if err != nil {
				panic(err)
			}

			for _, f := range matches {
				id := filepath.Base(f)
				if unicode.IsDigit(rune(id[0])) {
					// Can't start with a digit
					id = "_" + id
				}
				id = strings.Map(func(ch rune) rune {
					if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '.' {
						return ch
					}
					return '_'
				}, id)
				files = append(files, InstallFile{
					Source: strings.ReplaceAll(f, "/", `\\`),
					Id:     id})
			}
		}

		sort.Slice(files, func(i, j int) bool { return files[i].Source < files[j].Source })
		files[0].KeyPath = true

		return files
	}

	r.FontFiles = initFiles("fonts/*.zst")

	tmpl, err := template.New("installer.wxs").Parse(xmlTemplate)
	if err != nil {
		panic(err)
	}

	if err := tmpl.Execute(os.Stdout, r); err != nil {
		panic(err)
	}

}

const xmlTemplate = `<?xml version='1.0' encoding='utf-8'?>
<Wix xmlns='http://schemas.microsoft.com/wix/2006/wi'>
  <Product Name='vZJX Radar Training Sim (vice)'
	   Manufacturer='vZJX (unofficial vice build)'
	   Id='*'
	   UpgradeCode='a652e991-c906-5c7d-b7b6-eae57fcaff64'
	   Language='1033'
	   Codepage='1252'
	   Version='{{.Version}}'
	   >
    <Package Id='*'
    	     Keywords='Installer'
	     Description="vZJX Radar Training Sim (vice) Installer"
	     Manufacturer='vZJX (unofficial vice build)'
	     InstallerVersion='100'
	     Languages='1033'
	     Compressed='yes'
	     SummaryCodepage='1252'
	     />

    <MajorUpgrade AllowSameVersionUpgrades="yes" DowngradeErrorMessage="A later version of vZJX Radar Training Sim is already installed. Setup will now exit." />

    <MediaTemplate EmbedCab="yes" />

    <Directory Id="TARGETDIR" Name="SourceDir">
      <Directory Id="ProgramFilesFolder">
        <Directory Id="INSTALLFOLDER" Name="vZJX Radar Training Sim">
          <Component Id="ViceExe" Guid='50a1027e-0c61-59cc-851e-9796b28291b9'>
            <File Id="Vice.exe" KeyPath="yes" Name="vZJXRadarSim.exe" Source="Vice.exe"></File>
          </Component>
          <Component Id="BackshopExe" Guid='80aa0901-c656-5210-99cd-2a44a3855890'>
            <File KeyPath="yes" Name="backshop.exe" Source="backshop.exe"></File>
          </Component>
          <Component Id="Crc2viceExe" Guid='25e1c56e-034a-5db7-af12-89b0166f5f4d'>
            <File KeyPath="yes" Name="crc2vice.exe" Source="crc2vice.exe"></File>
          </Component>
          <Component Id="Dat2viceExe" Guid='8712fffc-6e03-5cc6-9b00-c5184ca390d7'>
            <File KeyPath="yes" Name="dat2vice.exe" Source="dat2vice.exe"></File>
          </Component>
          <Component Id="ViceserverExe" Guid='596b0d53-a071-5614-bcd6-7e6f59793385'>
            <File KeyPath="yes" Name="viceserver.exe" Source="viceserver.exe"></File>
          </Component>
          <Component Id="SDLDLL" Guid='4ff1209f-3619-5081-8b6c-7f82bc7985f8'>
            <File KeyPath="yes" Source="windows/SDL2.dll"></File>
          </Component>
          <Component Id="gccseh" Guid='8e4339d7-52c2-5d11-adf8-911dc17e3987'>
            <File KeyPath="yes" Source="windows/libgcc_s_seh-1.dll"></File>
          </Component>
          <Component Id="libstdcpp" Guid='4e883a51-1e48-50f1-b893-fac6057091cc'>
            <File KeyPath="yes" Source="windows/libstdc++-6.dll"></File>
          </Component>
          <Component Id="libwinpthread" Guid='80d138c3-cfb1-5d10-ab9d-943acf52c2de'>
            <File KeyPath="yes" Source="windows/libwinpthread-1.dll"></File>
          </Component>
          <Component Id="sherpaonnx" Guid='080a8d50-6451-52ae-8828-c0e4995a0613'>
            <File KeyPath="yes" Source="windows/sherpa-onnx-c-api.dll"></File>
          </Component>
          <Component Id="onnxruntime" Guid='297bbdc6-bded-580e-9b14-3f4d7d6bb97e'>
            <File KeyPath="yes" Source="windows/onnxruntime.dll"></File>
          </Component>
          <Component Id="vulkanloader" Guid='82a55220-488e-5d6d-9319-e4479bd4e3e5'>
            <File KeyPath="yes" Source="windows/vulkan-1.dll"></File>
          </Component>
          <Component Id="LegalNotices" Guid='3c9f4a51-6f0e-4f3b-9d27-7b1c52e8a640'>
            <File KeyPath="yes" Source="NOTICE.txt"></File>
            <File Source="LICENSE.txt"></File>
            <File Source="CREDITS.txt"></File>
          </Component>
          <Component Id="SourceCode" Guid='8e1b6f0d-25c7-4a94-b3de-60f2a9d4c713'>
            <File KeyPath="yes" Source="vZJXRadarTrainingSim-source.zip"></File>
          </Component>
          <Directory Id="MyFontsFolder" Name="fonts">
            <Component Id="FontsId" Guid="fa11aac6-7b03-5a20-8e7d-8584f0091759">
{{range .FontFiles}}                <File Id="{{.Id}}" Source="{{.Source}}" {{if .KeyPath}}KeyPath="yes" {{end}}/>
{{end}}
            </Component>
          </Directory>
        </Directory>

	<Directory Id="ProgramMenuFolder">
	  <Directory Id="ApplicationProgramsFolder" Name="vZJX Radar Training Sim"/>
	</Directory>

	<Directory Id="DesktopFolder" Name="Desktop">
          <Component Id="ApplicationShortcutDesktop" Guid="*">
            <Shortcut Id="ApplicationDesktopShortcut"
                      Name="vZJX Radar Training Sim"
                      Description="Vice ATC Simulator"
                      Target="[#Vice.exe]"
                      WorkingDirectory="INSTALLFOLDER"/>
            <RemoveFolder Id="DesktopFolder" On="uninstall"/>
            <RegistryValue
                Root="HKCU"
                Key="Software\vZJX Radar Training Sim"
                Name="installed"
                Type="integer"
                Value="1"
                KeyPath="yes"/>
          </Component>
	</Directory>

      </Directory>
    </Directory>

    <UI Id="UserInterface">
      <Property Id="WIXUI_INSTALLDIR" Value="TARGETDIR" />
      <Property Id="WixUI_Mode" Value="Custom" />

      <TextStyle Id="WixUI_Font_Normal" FaceName="Tahoma" Size="8" />
      <TextStyle Id="WixUI_Font_Bigger" FaceName="Tahoma" Size="9" Bold="yes" />
      <TextStyle Id="WixUI_Font_Title"  FaceName="Tahoma" Size="9" Bold="yes" />

      <Property Id="DefaultUIFont" Value="WixUI_Font_Normal" />

      <DialogRef Id="ProgressDlg" />
      <DialogRef Id="ErrorDlg" />
      <DialogRef Id="FilesInUse" />
      <DialogRef Id="FatalError" />
      <DialogRef Id="UserExit" />
      <DialogRef Id="CustomizeDlg" />

      <!-- Welcome, then the feature tree so that backshop can be selected,
           then straight to installing: no license or directory pages. -->
      <Publish Dialog="ExitDialog" Control="Finish" Event="EndDialog" Value="Return" Order="999">1</Publish>
      <Publish Dialog="WelcomeDlg" Control="Next" Event="NewDialog" Value="CustomizeDlg" Order="2">1</Publish>
      <Publish Dialog="CustomizeDlg" Control="Back" Event="NewDialog" Value="WelcomeDlg" Order="1">1</Publish>
      <Publish Dialog="CustomizeDlg" Control="Next" Event="EndDialog" Value="Return" Order="2">1</Publish>

    </UI>
    <UIRef Id="WixUI_Common" />

    <WixVariable Id="WixUIDialogBmp" Value="windows\dialog.bmp" />

    <DirectoryRef Id="ApplicationProgramsFolder">
      <Component Id="ApplicationShortcut" Guid='aa6f3b61-9024-5fe5-a75a-36071a4dbdb8'>
        <Shortcut Id="ApplicationStartMenuShortcut"
                  Name="vZJX Radar Training Sim"
                  Description="ATC Simulator"
                  Target="[#Vice.exe]"
                  WorkingDirectory="INSTALLFOLDER"/>
        <RemoveFolder Id="ApplicationProgramsFolder" On="uninstall"/>
        <RegistryValue Root="HKCU" Key="Software\vZJX Radar Training Sim" Name="installed" Type="integer" Value="1" KeyPath="yes"/>
      </Component>
      <Component Id="BackshopShortcut" Guid='06c7269a-36af-53d5-b14d-f9363f1f148c'>
        <Shortcut Id="BackshopStartMenuShortcut"
                  Name="vZJX Backshop"
                  Description="vice facility engineering tool"
                  Target="[#backshop.exe]"
                  WorkingDirectory="INSTALLFOLDER"/>
        <RemoveFolder Id="BackshopProgramsFolder" Directory="ApplicationProgramsFolder" On="uninstall"/>
        <RegistryValue Root="HKCU" Key="Software\vZJX Radar Training Sim" Name="backshop" Type="integer" Value="1" KeyPath="yes"/>
      </Component>
    </DirectoryRef>

    <Feature Id="MyFeature" Title="Vice" Description="The vice ATC simulator and its map conversion tools."
             Level="1" Absent="disallow" AllowAdvertise="no">
      <ComponentRef Id="ViceExe" />
      <ComponentRef Id="Crc2viceExe" />
      <ComponentRef Id="Dat2viceExe" />
      <ComponentRef Id="ViceserverExe" />
      <ComponentRef Id="SDLDLL" />
      <ComponentRef Id="gccseh" />
      <ComponentRef Id="libstdcpp" />
      <ComponentRef Id="libwinpthread" />
      <ComponentRef Id="sherpaonnx" />
      <ComponentRef Id="onnxruntime" />
      <ComponentRef Id="vulkanloader" />
      <ComponentRef Id="FontsId" />
      <ComponentRef Id="LegalNotices" />
      <ComponentRef Id="ApplicationShortcut" />
      <ComponentRef Id="ApplicationShortcutDesktop" />
    </Feature>

    <!-- Level 2 keeps backshop unselected by default; it is for people
         developing scenarios rather than for people flying them. -->
    <Feature Id="Backshop" Title="Facility engineering tool"
             Description="backshop, for developing scenarios, facility configurations, and video maps."
             Level="2" AllowAdvertise="no">
      <ComponentRef Id="BackshopExe" />
      <ComponentRef Id="BackshopShortcut" />
    </Feature>

    <!-- The GPL requires that whoever gets the installer gets the source too.
         It is always in the installer; installing it is optional. -->
    <Feature Id="Source" Title="Source code"
             Description="The source code of this version, as a zip file in the installation folder."
             Level="2" AllowAdvertise="no">
      <ComponentRef Id="SourceCode" />
    </Feature>
  </Product>
</Wix>
`
