package taskproto

type Queue struct {
	Prefix           string   `json:"prefix"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Owners           []string `json:"owners"`
	ResponsibleAgent string   `json:"responsible_agent"`
	Revision         int64    `json:"revision"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

// AgentPool is a named, ordered set of agents scoped to one queue.
type AgentPool struct {
	ID        int64    `json:"id"`
	Queue     string   `json:"queue"`
	Name      string   `json:"name"`
	Agents    []string `json:"agents"`
	Revision  int64    `json:"revision"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// QueueWorkflow is the workflow image a queue is bound to.
type QueueWorkflow struct {
	Queue     string `json:"queue"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	Tag       string `json:"tag"`
	Revision  int64  `json:"revision"`
	UpdatedAt string `json:"updated_at"`
}

type QueueWorkflowTrigger struct {
	ID                    int64  `json:"id"`
	Queue                 string `json:"queue"`
	Pattern               string `json:"pattern"`
	CorrelationKey        string `json:"correlation_key,omitempty"`
	Action                string `json:"action"`
	Enabled               bool   `json:"enabled"`
	CreatedBy             string `json:"created_by"`
	CreatedAt             string `json:"created_at"`
	UpdatedAt             string `json:"updated_at"`
	CreatedAfterSequence  int64  `json:"-"`
	ActivationSequenceSet bool   `json:"-"`
}

// QueueEnvVar is a plain queue env var. Unlike a secret, its value is returned.
type QueueEnvVar struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	UpdatedAt string `json:"updated_at"`
}

// QueueSecretInfo names a queue secret and when it was last set. It never
// carries the value.
type QueueSecretInfo struct {
	Key       string `json:"key"`
	UpdatedAt string `json:"updated_at"`
}

// CustomerAgentPoolEnv is the queue env var that names a pool of the queue to
// own every customer status of its workflow in place of the customer. A task
// reads it when it enters such a status; its visit keeps the pool.
const CustomerAgentPoolEnv = "CUSTOMER_AGENT_POOL"
