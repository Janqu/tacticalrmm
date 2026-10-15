package cmdsafety

import "testing"

func TestCheck(t *testing.T) {
	// Django qdt_mcp/tests.py DESTRUCTIVE list plus one case per remaining pattern.
	blocked := []string{
		"format C: /y /q", "diskpart", "dd if=/dev/zero of=/dev/sda bs=1M", "rm -rf /", "rm -rf ~",
		`Remove-Item -Recurse -Force C:\`, `del /f /s /q C:\*`, "vssadmin delete shadows /all /quiet",
		"wbadmin delete catalog -quiet", "bcdedit /set {default} recoveryenabled no",
		"mkfs.ext4 /dev/sdb1", "Clear-Disk -Number 0", "Remove-Partition -DiskNumber 1", "wipefs -a /dev/sda",
		"sdelete -z c:", "shred -n 3 /dev/sda", "sudo rm -rf --no-preserve-root /", "rm -fr /*",
		`rmdir /s /q C:\`, "cipher /w:C", "echo hi\nVSSADMIN Delete Shadows /all", "rm -rf /\n",
	}
	for _, text := range blocked {
		if Check(text) != ErrDangerous {
			t.Errorf("not blocked: %q", text)
		}
	}
	allowed := []string{
		"", "whoami", "Get-Service", "rm -rf /tmp/build", "rm -rf ./cache", `Remove-Item -Recurse -Force C:\Temp\x`,
		"format-table", "ls /dev/", "dd if=/dev/zero of=/tmp/file bs=1M count=1", "del C:\\temp\\x.txt",
	}
	for _, text := range allowed {
		if err := Check(text); err != nil {
			t.Errorf("wrongly blocked: %q", text)
		}
	}
}
