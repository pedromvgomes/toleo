package platform

import "testing"

func TestContractLineIsReadBack(t *testing.T) {
	got, ok := ReadContract([]byte("# head\n" + ContractLine() + "\nname: x\n"))
	if !ok || got != ScaffoldContract {
		t.Errorf("ReadContract = %d, %v, want %d", got, ok, ScaffoldContract)
	}
}

func TestReadContractToleratesSpacingAndCarriageReturns(t *testing.T) {
	got, ok := ReadContract([]byte("# toleo-scaffold-contract:   7  \r\n"))
	if !ok || got != 7 {
		t.Errorf("ReadContract = %d, %v, want 7", got, ok)
	}
}

func TestReadContractReportsAMissingOrMalformedLine(t *testing.T) {
	for name, content := range map[string]string{
		"missing":     "name: x\n",
		"not a count": "# toleo-scaffold-contract: one\n",
		"empty":       "# toleo-scaffold-contract:\n",
		"not comment": "toleo-scaffold-contract: 1\n",
	} {
		if got, ok := ReadContract([]byte(content)); ok {
			t.Errorf("%s: ReadContract = %d, true, want false", name, got)
		}
	}
}
